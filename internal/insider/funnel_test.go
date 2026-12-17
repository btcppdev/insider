package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testReaderFunnelStore(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	e := FunnelEvent{JourneyID: randomUUID(), ArticleID: randomUUID(), Stage: "paywall_view", Audience: "anonymous", Device: "mobile", CreatedAt: now}
	for range 3 {
		if err := s.RecordFunnelEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	c := FunnelCheckout{FunnelEvent: e, Key: randomUUID(), PersonID: randomUUID(), OrderID: "order-" + randomID(), CheckoutID: randomUUID()}
	c.Stage, c.Offer, c.Provider = "checkout_started", "annual", "stripe"
	if err := s.RecordFunnelCheckout(ctx, c); err != nil {
		t.Fatal(err)
	}
	filter := FunnelFilter{Since: now.Add(-time.Hour), ArticleID: e.ArticleID, Audience: "anonymous", Device: "mobile", Offer: "annual", Provider: "stripe"}
	check := func(stage string, want int) {
		t.Helper()
		rows, err := s.FunnelCounts(ctx, filter)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Stage == stage && r.Count != want {
				t.Fatalf("%s=%d, want %d", stage, r.Count, want)
			}
		}
	}
	check("paywall_view", 1)
	check("checkout_started", 1)
	check("payment_confirmed", 0)
	p := FunnelPayment{EventID: randomID(), PersonID: c.PersonID, OrderID: c.OrderID, CheckoutID: c.CheckoutID, Offer: c.Offer, Provider: c.Provider, PaidAt: now, CreatedAt: now}
	wrong := p
	wrong.EventID = randomID()
	wrong.PersonID = randomUUID()
	if err := s.RecordFunnelPayment(ctx, wrong); err != nil {
		t.Fatal(err)
	}
	check("payment_confirmed", 0)
	for range 3 {
		if err := s.RecordFunnelPayment(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	check("payment_confirmed", 1)
	// A recurring invoice has a new order ID but the same subscription checkout;
	// retries and subsequent renewal invoices must not create another conversion.
	p.EventID = randomID()
	p.OrderID = "renewal-" + randomID()
	p.PaidAt = now.Add(28 * 24 * time.Hour)
	if err := s.RecordFunnelPayment(ctx, p); err != nil {
		t.Fatal(err)
	}
	check("payment_confirmed", 1)
	duplicate := c
	duplicate.Key = randomUUID()
	if err := s.RecordFunnelCheckout(ctx, duplicate); err != nil {
		t.Fatal(err)
	}
	check("checkout_started", 1)
	e.Stage = "article_opened"
	if err := s.RecordFunnelEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	check("article_opened", 1)
	// A reader can consider monthly/Lightning, then buy annual/card. The
	// abandoned selection retains its views, but must not inherit that sale.
	choice := e
	choice.Stage, choice.Offer, choice.Provider = "offer_selected", "monthly", "opennode"
	if err := s.RecordFunnelEvent(ctx, choice); err != nil {
		t.Fatal(err)
	}
	filter.Offer, filter.Provider = "monthly", "opennode"
	check("paywall_view", 1)
	check("offer_selected", 1)
	check("checkout_started", 0)
	check("payment_confirmed", 0)
	check("article_opened", 0)
	filter.Offer, filter.Provider = "annual", "stripe"
	filter.Device = "desktop"
	check("payment_confirmed", 0)
	filter.Device = "mobile"
	// Settlement can win the race with the checkout response.
	e2 := e
	e2.JourneyID = randomUUID()
	e2.Stage = "checkout_started"
	e2.Offer = "annual"
	e2.Provider = "stripe"
	c2 := FunnelCheckout{FunnelEvent: e2, Key: randomUUID(), PersonID: randomUUID(), OrderID: randomID()}
	p2 := FunnelPayment{EventID: randomID(), PersonID: c2.PersonID, OrderID: c2.OrderID, Offer: c2.Offer, Provider: c2.Provider, PaidAt: now, CreatedAt: now}
	if err := s.RecordFunnelPayment(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFunnelCheckout(ctx, c2); err != nil {
		t.Fatal(err)
	}
	check("payment_confirmed", 2)
	// Account deletion removes linked raw journeys and blocks late callbacks.
	if err := s.BeginAccountDeletion(ctx, c.PersonID, "account-deleted:"+c.PersonID, now); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFunnelCheckout(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFunnelPayment(ctx, p); err != nil {
		t.Fatal(err)
	}
	check("payment_confirmed", 1)
	check("paywall_view", 0)
	if err := s.PruneFunnel(ctx, now.Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	check("payment_confirmed", 0)
	check("checkout_started", 0)
}
func TestReaderFunnelMemory(t *testing.T) { testReaderFunnelStore(t, NewMemoryStore()) }
func TestReaderFunnelPostgres(t *testing.T) {
	db := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if db == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL not set")
	}
	s, err := openTestPostgres(t, context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testReaderFunnelStore(t, s)
}

func TestPublicCheckoutAndArticleSignIn(t *testing.T) {
	p := testPublication()
	p.Access, p.Status = AccessMembers, StatusPublished
	p.Markdown = "SECRET PAID BODY THAT MUST NOT BE IN A CHECKOUT"
	s := NewServer(ServerConfig{DemoMode: true, BaseURL: "http://example.test"}, NewMemoryStore(p), log.New(io.Discard, "", 0))
	for _, path := range []string{"/checkout?article=" + p.Slug, "/checkout?term=monthly&return_to=%2Fp%2F" + p.Slug, "/checkout?term=annual&return_to=%2Fp%2F" + p.Slug} {
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), p.Markdown) || !strings.Contains(w.Body.String(), "Pay with Lightning") || !strings.Contains(w.Body.String(), `data-person=""`) || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("public offer failed", path, w.Code)
		}
	}
	for _, access := range []AccessLevel{AccessMembers, AccessSubscribers} {
		p.Access = access
		s.store = NewMemoryStore(p)
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
		links := regexp.MustCompile(`href="(/auth/login[^"]*)"`).FindAllStringSubmatch(w.Body.String(), -1)
		if len(links) < 3 {
			t.Fatal("missing sign-in paths")
		}
		for _, link := range links {
			u, _ := url.Parse(html.UnescapeString(link[1]))
			if u.Query().Get("return_to") != "/p/"+p.Slug {
				t.Fatal("sign-in lost article", link)
			}
		}
	}
	p.Access = AccessMembers
	s.store = NewMemoryStore(p)
	// No-JS sign-in retains the offer but does not create a purchase.
	q := url.Values{"term": {"monthly"}, "payment_provider": {"opennode"}, "return_to": {"/p/" + p.Slug}}
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/checkout/signin?"+q.Encode(), nil))
	login, _ := url.Parse(w.Header().Get("Location"))
	back, _ := url.Parse(login.Query().Get("return_to"))
	if w.Code != 303 || login.Path != "/auth/login" || back.Query().Get("term") != "monthly" || back.Query().Get("payment_provider") != "opennode" || back.Query().Get("return_to") != "/p/"+p.Slug {
		t.Fatal("sign-in dropped selected offer")
	}
	for _, path := range []string{"/account/membership/checkout", "/p/" + p.Slug + "/purchase"} {
		r := httptest.NewRequest("POST", path, strings.NewReader("payment_provider=stripe&term=annual"))
		r.Header.Set("Accept", "application/json")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatal("anonymous payment accepted", w.Code)
		}
	}
}

func TestReaderFunnelBrowserEventsCannotInventPayments(t *testing.T) {
	p := testPublication()
	p.Access, p.Status = AccessMembers, StatusPublished
	store := NewMemoryStore(p)
	s := NewServer(ServerConfig{BaseURL: "http://example.test", TrackingSecret: []byte("funnel-test-secret"), DemoMode: true}, store, log.New(io.Discard, "", 0))
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == funnelCookieName {
			cookie = c
		}
	}
	token := regexp.MustCompile(`data-funnel-token="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if cookie == nil || len(token) != 2 || !cookie.HttpOnly || cookie.MaxAge != 86400 {
		t.Fatal("missing protected funnel context")
	}
	for _, tc := range []struct {
		kind, stage, origin, token string
		want                       int
	}{
		{"paywall", "paywall_view", "http://example.test", token[1], 204},
		{"paywall", "paywall_view", "http://example.test", token[1], 204},
		{"paywall", "payment_confirmed", "http://example.test", token[1], 400},
		{"paywall", "signin_completed", "http://example.test", token[1], 400},
		{"article", "article_opened", "http://example.test", token[1], 400},
		{"paywall", "paywall_view", "https://elsewhere.test", token[1], 403},
		{"paywall", "paywall_view", "http://example.test", token[1] + "x", 400},
	} {
		body, _ := json.Marshal(map[string]string{"Kind": tc.kind, "Stage": tc.stage, "Token": tc.token})
		r := httptest.NewRequest("POST", "http://example.test/events/reader", bytes.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Origin", tc.origin)
		out := httptest.NewRecorder()
		s.Routes().ServeHTTP(out, r)
		if out.Code != tc.want {
			t.Fatal(tc.stage, out.Code, out.Body.String())
		}
	}
	if len(store.funnelEvents) != 1 {
		t.Fatal("browser events not deduplicated")
	}
	for _, header := range []string{"DNT", "Sec-GPC"} {
		r := httptest.NewRequest("GET", "/p/"+p.Slug, nil)
		r.Header.Set(header, "1")
		out := httptest.NewRecorder()
		s.Routes().ServeHTTP(out, r)
		if strings.Contains(out.Body.String(), "data-funnel-token=") || len(out.Result().Cookies()) != 0 {
			t.Fatal("tracking opt-out ignored")
		}
	}
	reader, _, _ := checkoutTestSession(s)
	r := httptest.NewRequest("GET", "/studio/funnel", nil)
	r.AddCookie(reader)
	out := httptest.NewRecorder()
	s.Routes().ServeHTTP(out, r)
	if out.Code == 200 {
		t.Fatal("reader could view editorial analytics")
	}
}

func TestReaderFunnelVerifiedSettlement(t *testing.T) {
	p := testPublication()
	p.Access, p.Status = AccessMembers, StatusPublished
	store := NewMemoryStore(p)
	mailer := testReceiptMailer(t)
	defer mailer.Close()
	s := NewServer(ServerConfig{TrackingSecret: []byte("funnel-test-secret"), CommerceFulfillmentToken: "fulfillment-secret", MailerFrom: "Insider <insider@example.test>", MailerDomain: "example.test", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
	now := time.Now().UTC()
	c := FunnelCheckout{FunnelEvent: FunnelEvent{JourneyID: randomUUID(), ArticleID: p.ID, Stage: "checkout_started", Offer: "article", Provider: "stripe", Audience: "anonymous", Device: "mobile", CreatedAt: now}, Key: randomUUID(), PersonID: "reader-funnel", OrderID: "order-funnel"}
	if err := store.RecordFunnelCheckout(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	payload := openAccessFulfillmentPayload{
		EventID: "article-funnel-settlement", EventKind: OpenAccessSettled, ProductCode: openAccessArticleProduct,
		ResourceID: p.ID, SourceReference: "purchase-funnel", OrderPublicID: c.OrderID, PersonID: c.PersonID, BuyerEmail: "reader@example.test",
		Description: "Article unlock", Provider: c.Provider, ProviderReference: "cs_funnel", MerchantName: "bitcoin++",
		AmountCents: DefaultArticleUnlockCents, Currency: "USD", QuotedAt: now.Add(-time.Minute), OccurredAt: now,
	}
	body, _ := json.Marshal(payload)
	for _, authenticated := range []bool{false, true, true} {
		r := httptest.NewRequest("POST", "/api/internal/commerce/open-access", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", payload.EventID)
		wantStatus, wantCount := 401, 0
		if authenticated {
			r.Header.Set("Authorization", "Bearer fulfillment-secret")
			wantStatus, wantCount = 200, 1
		}
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		if w.Code != wantStatus {
			t.Fatalf("settlement status %d: %s", w.Code, w.Body.String())
		}
		rows, err := store.FunnelCounts(context.Background(), FunnelFilter{Since: now.Add(-time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Stage == "payment_confirmed" && row.Count != wantCount {
				t.Fatalf("confirmed=%d, want %d", row.Count, wantCount)
			}
		}
	}
}
