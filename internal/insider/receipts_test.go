package insider

import (
	"context"
	"errors"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReceiptPageIsBrandedPrintableAndAccountPrivate(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, time.September, 14, 19, 0, 0, 0, time.UTC)
	receipt := &Receipt{
		SourceReference: "service-purchase:one", OrderPublicID: "order-public-one", PersonID: "person-1",
		BuyerEmail: "reader@example.test", ProductCode: monthlyMembershipProduct,
		Description: "Bitcoin++ Insider one-month membership", Provider: "opennode", ProviderReference: "charge-one",
		MerchantName: "Bitcoin++ Test Merchant", AmountCents: MonthlyMembershipCents, SettledSats: 21_000,
		Currency: "USD", QuotedAt: now.Add(-time.Minute), PaidAt: now,
	}
	if _, err := store.SaveReceipt(context.Background(), receipt); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev"}, store, log.New(io.Discard, "", 0))
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, &User{Author: Author{PersonID: "person-1", Name: "Reader"}})
	request := httptest.NewRequest(http.MethodGet, "/account/receipts/"+receipt.ID, nil)
	request.AddCookie(cookieRecorder.Result().Cookies()[0])
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	body := html.UnescapeString(response.Body.String())
	if response.Code != http.StatusOK || !strings.Contains(body, "Bitcoin++ Test Merchant") || !strings.Contains(body, "21000 sats") || !strings.Contains(body, "data-print-receipt") {
		t.Fatalf("receipt page = %d: %s", response.Code, response.Body.String())
	}
	otherCookie := httptest.NewRecorder()
	server.sessions.Create(otherCookie, &User{Author: Author{PersonID: "person-2", Name: "Other"}})
	request = httptest.NewRequest(http.MethodGet, "/account/receipts/"+receipt.ID, nil)
	request.AddCookie(otherCookie.Result().Cookies()[0])
	response = httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("another account read receipt: %d", response.Code)
	}
}

func TestReceiptAdjustmentsAreAppendOnlyAndVisible(t *testing.T) {
	store := NewMemoryStore()
	now := time.Date(2026, time.September, 14, 19, 0, 0, 0, time.UTC)
	receipt := &Receipt{
		SourceReference: "service-purchase:adjusted", OrderPublicID: "order-public-adjusted", PersonID: "person-adjusted",
		BuyerEmail: "adjusted@example.test", ProductCode: openAccessArticleProduct,
		Description: "Bitcoin++ Insider article unlock", Provider: "stripe", ProviderReference: "pi_original",
		MerchantName: "Bitcoin++ Test Merchant", AmountCents: DefaultArticleUnlockCents,
		Currency: "USD", QuotedAt: now.Add(-time.Minute), PaidAt: now,
	}
	if created, err := store.SaveReceipt(context.Background(), receipt); err != nil || !created {
		t.Fatalf("save receipt = %v, %v", created, err)
	}
	adjustment := &ReceiptAdjustment{
		SourceReference: "stripe:refund-one", ReceiptSourceReference: receipt.SourceReference,
		PersonID: receipt.PersonID, ProviderReference: "re_one", AmountCents: 100, Currency: "USD",
		Reason: "requested_by_customer", AdjustedAt: now.Add(time.Hour),
	}
	if created, err := store.SaveReceiptAdjustment(context.Background(), adjustment); err != nil || !created {
		t.Fatalf("save adjustment = %v, %v", created, err)
	}
	if created, err := store.SaveReceiptAdjustment(context.Background(), adjustment); err != nil || created {
		t.Fatalf("exact adjustment replay = %v, %v", created, err)
	}
	changed := *adjustment
	changed.AmountCents++
	if _, err := store.SaveReceiptAdjustment(context.Background(), &changed); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("changed adjustment replay = %v", err)
	}
	overRefund := &ReceiptAdjustment{
		SourceReference: "stripe:refund-two", ReceiptSourceReference: receipt.SourceReference,
		PersonID: receipt.PersonID, ProviderReference: "re_two", AmountCents: 111, Currency: "USD",
		Reason: "duplicate", AdjustedAt: now.Add(2 * time.Hour),
	}
	if _, err := store.SaveReceiptAdjustment(context.Background(), overRefund); err == nil {
		t.Fatal("accepted adjustments exceeding original payment")
	}

	loaded, err := store.ReceiptByIDForPerson(context.Background(), receipt.PersonID, receipt.ID)
	if err != nil || len(loaded.Adjustments) != 1 || loaded.RefundedCents() != 100 || loaded.NetPaidCents() != 110 {
		t.Fatalf("adjusted receipt = %#v, %v", loaded, err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev"}, store, log.New(io.Discard, "", 0))
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, &User{Author: Author{PersonID: receipt.PersonID, Name: "Reader"}})
	request := httptest.NewRequest(http.MethodGet, "/account/receipts/"+receipt.ID, nil)
	request.AddCookie(cookieRecorder.Result().Cookies()[0])
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	body := html.UnescapeString(response.Body.String())
	for _, expected := range []string{"Refund adjustments", "requested_by_customer", adjustment.AdjustmentNumber, "$1.10", "Original total"} {
		if response.Code != http.StatusOK || !strings.Contains(body, expected) {
			t.Fatalf("adjusted receipt missing %q: %d %s", expected, response.Code, body)
		}
	}
}
