package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSubCentRefundFulfillmentAndReceipt(t *testing.T) {
	store := NewMemoryStore()
	sent := make(chan directMailerJob, 3)
	mailer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var job directMailerJob
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			t.Error(err)
		}
		sent <- job
		w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer mailer.Close()
	server := NewServer(ServerConfig{CommerceFulfillmentToken: "fulfillment-secret", MailerFrom: "Insider <insider@example.test>", MailerDomain: "example.test", MailerSecret: "fixture", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
	now := time.Now().UTC().Truncate(time.Microsecond)
	payload := openAccessFulfillmentPayload{EventID: "opennode:subcent-paid", EventKind: OpenAccessSettled, ProductCode: monthlyMembershipProduct, SourceReference: "purchase:subcent", OrderPublicID: "order-subcent", PersonID: "reader-subcent", BuyerEmail: "reader@example.test", Description: "Insider membership", Provider: "opennode", ProviderReference: "charge-subcent", MerchantName: "bitcoin++", AmountCents: MonthlyMembershipCents, SettledSats: 1000000, Currency: "USD", QuotedAt: now.Add(-time.Minute), OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0)}
	post := func(payload openAccessFulfillmentPayload) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(payload)
		request := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(raw)))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer fulfillment-secret")
		request.Header.Set("Idempotency-Key", payload.EventID)
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, request)
		return response
	}
	if response := post(payload); response.Code != http.StatusOK {
		t.Fatalf("settlement: %d %s", response.Code, response.Body.String())
	}
	server.processTransactionalEmails(context.Background(), 10)
	payload.ReversesEventID = payload.EventID
	payload.EventID = "refund:subcent"
	payload.EventKind = OpenAccessReversed
	payload.AccessAction = "retain"
	payload.AdjustmentReference = "wallet:subcent"
	payload.AdjustmentAmountSatoshis = 1
	payload.AdjustmentAmountCents = 0
	payload.AdjustmentReason = "permanent_closure"
	payload.OccurredAt = now.Add(time.Second)
	payload.AccessStartsAt = time.Time{}
	payload.AccessEndsAt = time.Time{}
	for i := 0; i < 2; i++ {
		if response := post(payload); response.Code != http.StatusOK {
			t.Fatalf("refund/replay: %d %s", response.Code, response.Body.String())
		}
	}
	server.processTransactionalEmails(context.Background(), 10)
	receipts, err := store.ReceiptsByPerson(context.Background(), payload.PersonID)
	if err != nil || len(receipts) != 1 || len(receipts[0].Adjustments) != 1 || receipts[0].RefundedCents() != 0 || receipts[0].Adjustments[0].AmountSatoshis != 1 {
		t.Fatalf("sub-cent receipt: %+v %v", receipts, err)
	}
	if len(sent) != 2 {
		t.Fatalf("unexpected receipt delivery count %d", len(sent))
	}
	<-sent
	refundMail := <-sent
	if !strings.Contains(refundMail.Text, "Bitcoin refunded: 1 sats") || !strings.Contains(refundMail.HTML, "1 sats") {
		t.Fatalf("sub-cent amount missing from email: %+v", refundMail)
	}
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, &User{Author: Author{PersonID: payload.PersonID, Name: "Reader"}})
	request := httptest.NewRequest(http.MethodGet, "/account/receipts/"+receipts[0].ID, nil)
	request.AddCookie(cookie.Result().Cookies()[0])
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Bitcoin refunded: 1 sats") {
		t.Fatalf("sub-cent account receipt hidden: %d %s", response.Code, response.Body.String())
	}
	for _, mode := range []string{"no sats", "negative cents", "unknown original", "stripe"} {
		bad := payload
		bad.EventID += "-" + mode
		bad.AdjustmentReference += "-" + mode
		switch mode {
		case "no sats":
			bad.AdjustmentAmountSatoshis = 0
		case "negative cents":
			bad.AdjustmentAmountCents = -1
		case "unknown original":
			bad.SettledSats = 0
		case "stripe":
			bad.Provider = "stripe"
		}
		if response := post(bad); response.Code != http.StatusBadRequest {
			t.Fatalf("%s accepted: %d %s", mode, response.Code, response.Body.String())
		}
	}
}
