package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func giftSession(t *testing.T, s *Server, person string) (*http.Cookie, string) {
	t.Helper()
	out := httptest.NewRecorder()
	s.sessions.Create(out, &User{Author: Author{PersonID: person, Name: person}, Email: person + "@example.test"})
	cookie := out.Result().Cookies()[0]
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(cookie)
	_, csrf := s.sessions.Current(r)
	return cookie, csrf
}

func giftRequest(s *Server, method, path string, cookie *http.Cookie, values url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(values.Encode()))
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if method == "POST" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	out := httptest.NewRecorder()
	s.Routes().ServeHTTP(out, r)
	return out
}

func giftFulfillment(s *Server, p openAccessFulfillmentPayload, token string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(p)
	r := httptest.NewRequest("POST", "/api/internal/commerce/open-access", strings.NewReader(string(body)))
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Idempotency-Key", p.EventID)
	r.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	s.Routes().ServeHTTP(out, r)
	return out
}

func TestGiftCheckoutFulfillmentAndRecipientFlow(t *testing.T) {
	ctx := context.Background()
	p := testPublication()
	p.ID = randomUUID()
	p.Access = AccessMembers
	p.PublicAt = nil
	p.Markdown = strings.Repeat("Public preview paragraph.\n\n", 20) + strings.Repeat("Private funded reporting.\n\n", 80) + "hidden-gift-reporting-marker"
	store := NewMemoryStore(p)
	campaign, _ := NewOpenAccessCampaign(p.ID, 210, 0)
	if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
		t.Fatal(err)
	}
	var checkout openAccessCheckoutRequest
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer checkout-secret" {
			t.Error("missing commerce authentication")
		}
		if err := json.NewDecoder(r.Body).Decode(&checkout); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"checkout_url":"https://checkout.example.test/gifts"}`)
	}))
	defer commerce.Close()
	mailer := testReceiptMailer(t)
	defer mailer.Close()
	s := NewServer(ServerConfig{BaseURL: "https://insider.example.test", BitcoinPlusPlus: "https://btcpp.dev", TrackingSecret: []byte("gift-test-secret"), CommerceToken: "checkout-secret", CommerceCheckoutEndpoint: commerce.URL, CommerceFulfillmentToken: "fulfillment-secret", MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
	buyer, csrf := giftSession(t, s, "buyer")
	values := url.Values{"csrf": {csrf}, "request_id": {"gift-checkout-request-1"}, "quantity": {"custom"}, "custom_quantity": {"7"}, "include_buyer": {"yes"}, "amount_cents": {"1"}, "payment_provider": {"stripe"}, "quote_expires_at": {time.Now().Add(40 * time.Minute).Format(time.RFC3339)}}
	response := giftRequest(s, "POST", "/p/"+p.Slug+"/gifts/checkout", buyer, values)
	if response.Code != 303 || response.Header().Get("Location") != "https://checkout.example.test/gifts" {
		t.Fatalf("checkout %d %s", response.Code, response.Body.String())
	}
	if checkout.AmountCents != 1680 || checkout.GiftQuantity != 7 || !checkout.GiftIncludeBuyer || checkout.ContributionPublicationID != p.ID || checkout.PersonID != "buyer" {
		t.Fatalf("wrong quote %#v", checkout)
	}
	link, err := store.GiftLink(ctx, checkout.GiftLinkID)
	if err != nil || link.Remaining != 0 {
		t.Fatal("checkout granted before settlement", link, err)
	}
	paidAt := time.Now().UTC().Truncate(time.Microsecond)
	payload := openAccessFulfillmentPayload{EventID: "stripe:gifts-1", EventKind: OpenAccessSettled, ProductCode: giftReadsProduct, ResourceID: p.ID, ContributionPublicationID: p.ID,
		GiftLinkID: link.ID, GiftQuantity: 7, GiftIncludeBuyer: true, SourceReference: "service-purchase:gift-1", OrderPublicID: "gift-order-1", PersonID: "buyer", BuyerEmail: "buyer@example.test",
		Description: giftDescription(7, true), Provider: "stripe", ProviderReference: "cs_gifts", MerchantName: "btcplusplus LLC", AmountCents: 1848, TaxCents: 168, Currency: "USD", QuotedAt: paidAt.Add(-time.Minute), OccurredAt: paidAt}
	if out := giftFulfillment(s, payload, "wrong"); out.Code != 401 {
		t.Fatal("unauthenticated fulfillment", out.Code)
	}
	for i := 0; i < 2; i++ {
		if out := giftFulfillment(s, payload, "fulfillment-secret"); out.Code != 200 {
			t.Fatalf("fulfillment %d %s", out.Code, out.Body.String())
		}
	}
	link, _ = store.GiftLink(ctx, link.ID)
	if link.Remaining != 7 {
		t.Fatal("settlement duplicated gift reads", link)
	}
	current, _ := store.OpenAccessCampaign(ctx, p.ID)
	if current.FundedCents != 1680 || current.ContributorCount != 1 {
		t.Fatal("gift funding counted incorrectly", current)
	}
	receipts, _ := store.ReceiptsByPerson(ctx, "buyer")
	if len(receipts) != 1 || receipts[0].AmountCents != 1848 || receipts[0].TaxCents != 168 {
		t.Fatal("receipt missing tax", receipts)
	}
	giftPath := "/g/" + link.ID + "/" + s.giftToken(link.ID)
	for i := 0; i < 3; i++ {
		out := giftRequest(s, "GET", giftPath, nil, nil)
		if out.Code != 200 || strings.Contains(out.Body.String(), "hidden-gift-reporting-marker") || strings.Contains(out.Body.String(), "buyer@example.test") || !strings.Contains(out.Body.String(), "Sign in to claim a free read") {
			t.Fatalf("gift preview %d %s", out.Code, out.Body.String())
		}
		if out.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(out.Header().Get("X-Robots-Tag"), "noindex") {
			t.Fatal("gift link headers missing")
		}
	}
	link, _ = store.GiftLink(ctx, link.ID)
	if link.Remaining != 7 {
		t.Fatal("GET consumed a gift")
	}
	if out := giftRequest(s, "GET", "/g/"+link.ID+"/tampered", nil, nil); out.Code != 404 {
		t.Fatal("invalid token accepted")
	}
	recipient, recipientCSRF := giftSession(t, s, "recipient")
	if out := giftRequest(s, "GET", "/account/gifts/"+link.ID, recipient, nil); out.Code != 404 {
		t.Fatal("another account saw link management")
	}
	if out := giftRequest(s, "POST", giftPath+"/claim", recipient, nil); out.Code != 400 {
		t.Fatal("missing CSRF accepted", out.Code)
	}
	for i := 0; i < 2; i++ {
		out := giftRequest(s, "POST", giftPath+"/claim", recipient, url.Values{"csrf": {recipientCSRF}})
		if out.Code != 303 {
			t.Fatal("claim", out.Code, out.Body.String())
		}
	}
	link, _ = store.GiftLink(ctx, link.ID)
	if link.Remaining != 6 || link.Claimed != 1 {
		t.Fatal("repeat claim consumed reads", link)
	}
	article := giftRequest(s, "GET", "/p/"+p.Slug, recipient, nil)
	if article.Code != 200 || !strings.Contains(article.Body.String(), "hidden-gift-reporting-marker") {
		t.Fatal("claimed article is still gated")
	}
	account := giftRequest(s, "GET", "/account", buyer, nil)
	if account.Code != 200 || !strings.Contains(account.Body.String(), "6 reads remaining") || strings.Contains(account.Body.String(), "recipient@example.test") {
		t.Fatal("buyer account missing private aggregate inventory", account.Code)
	}
	// The refund preserves previously claimed access, removes unused credits,
	// adjusts the funding total, and creates one branded adjustment receipt.
	refund := payload
	refund.EventID = "refund:gifts-1"
	refund.EventKind = OpenAccessReversed
	refund.ReversesEventID = payload.EventID
	refund.AccessAction = "retain"
	refund.AdjustmentReference = "re_gifts"
	refund.AdjustmentAmountCents = payload.AmountCents
	refund.AdjustmentReason = "requested"
	refund.OccurredAt = paidAt.Add(time.Minute)
	for i := 0; i < 2; i++ {
		if out := giftFulfillment(s, refund, "fulfillment-secret"); out.Code != 200 {
			t.Fatal("refund", out.Code, out.Body.String())
		}
	}
	link, _ = store.GiftLink(ctx, link.ID)
	current, _ = store.OpenAccessCampaign(ctx, p.ID)
	receipts, _ = store.ReceiptsByPerson(ctx, "buyer")
	if link.Remaining != 0 || current.FundedCents != 0 || len(receipts[0].Adjustments) != 1 {
		t.Fatal("refund did not reconcile", link, current, receipts)
	}
	if access, _ := store.HasPaidAccess(ctx, "recipient", p.ID, time.Now()); !access {
		t.Fatal("reviewed retain refund removed recipient access")
	}
}

func TestGiftCheckoutRejectsInvalidQuantityAndHonorsSalesGate(t *testing.T) {
	p := testPublication()
	p.Access = AccessMembers
	store := NewMemoryStore(p)
	s := NewServer(ServerConfig{BaseURL: "http://example.test", TrackingSecret: []byte("test"), DemoMode: true}, store, log.New(io.Discard, "", 0))
	cookie, csrf := giftSession(t, s, "buyer")
	for _, quantity := range []string{"0", "-1", "1001", "999999999999999999999", "1.5", "custom"} {
		out := giftRequest(s, "POST", "/p/"+p.Slug+"/gifts/checkout", cookie, url.Values{"csrf": {csrf}, "quantity": {quantity}})
		if out.Code != 400 {
			t.Fatalf("quantity %s = %d", quantity, out.Code)
		}
	}
	s.config.LegacyCheckoutDisabled = true
	out := giftRequest(s, "POST", "/p/"+p.Slug+"/gifts/checkout", cookie, url.Values{"csrf": {csrf}, "quantity": {"5"}})
	if out.Code != 503 {
		t.Fatal("disabled checkout accepted", out.Code)
	}
	if links, _ := store.GiftLinksByPerson(context.Background(), "buyer"); len(links) != 0 {
		t.Fatal("invalid checkout created links")
	}
}
