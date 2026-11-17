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

func TestMembershipCheckoutIsOwnedByInsiderAndKeepsEmailIndependent(t *testing.T) {
	var received openAccessCheckoutRequest
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer commerce-secret" || r.Header.Get("Idempotency-Key") != "membership-request-1" {
			t.Errorf("commerce headers = %#v", r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"checkout_url":"https://checkout.example.test/membership"}`)
	}))
	defer commerce.Close()
	store := NewMemoryStore()
	server := NewServer(ServerConfig{
		BaseURL: "https://insider.btcpp.dev", BitcoinPlusPlus: "https://btcpp.dev",
		CommerceCheckoutEndpoint: commerce.URL, CommerceToken: "commerce-secret", TrackingSecret: []byte("tracking-secret"),
	}, store, log.New(io.Discard, "", 0))
	user := &User{Author: Author{PersonID: "person-1", Name: "Reader"}, Email: "reader@example.test"}
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, user)
	cookie := cookieRecorder.Result().Cookies()[0]
	csrfRequest := httptest.NewRequest(http.MethodGet, "/account", nil)
	csrfRequest.AddCookie(cookie)
	_, csrf := server.sessions.Current(csrfRequest)
	form := url.Values{
		"csrf": {csrf}, "request_id": {"membership-request-1"}, "term": {"monthly"},
		"payment_provider": {"opennode"}, "quote_expires_at": {time.Now().UTC().Add(commerceQuoteTTL).Format(time.RFC3339)},
	}
	request := httptest.NewRequest(http.MethodPost, "/account/membership/checkout", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "https://checkout.example.test/membership" {
		t.Fatalf("checkout response = %d %q: %s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	if received.ProductCode != monthlyMembershipProduct || received.AmountCents != MonthlyMembershipCents || received.PersonID != user.PersonID || received.PaymentProvider != "opennode" || received.ContributionPublicationID != "" {
		t.Fatalf("membership checkout = %#v", received)
	}
	if subscriber, err := store.SubscriberByPersonID(context.Background(), user.PersonID); err == nil || subscriber != nil {
		t.Fatalf("payment checkout changed email subscription: %#v, %v", subscriber, err)
	}
}

func TestRecurringMembershipConsentAndCheckout(t *testing.T) {
	var received []openAccessCheckoutRequest
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/status") {
			w.WriteHeader(404)
			return
		}
		var payload openAccessCheckoutRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		received = append(received, payload)
		_, _ = io.WriteString(w, `{"checkout_url":"https://checkout.stripe.com/test","checkout_id":"saved-checkout"}`)
	}))
	defer commerce.Close()
	store := NewMemoryStore()
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev", CommerceCheckoutEndpoint: commerce.URL + "/checkout", CommerceManagementEndpoint: commerce.URL, CommerceToken: "private-test", RecurringMembershipEnabled: true, LegacyCheckoutDisabled: true}, store, log.New(io.Discard, "", 0))
	user := &User{Author: Author{PersonID: "person-1"}, Email: "reader@example.test"}
	cookies := httptest.NewRecorder()
	server.sessions.Create(cookies, user)
	cookie := cookies.Result().Cookies()[0]
	get := httptest.NewRequest("GET", "/account", nil)
	get.AddCookie(cookie)
	_, csrf := server.sessions.Current(get)
	page := httptest.NewRecorder()
	server.Routes().ServeHTTP(page, get)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "renews automatically until I cancel") || !strings.Contains(page.Body.String(), "$21/month + tax") {
		t.Fatal("missing renewal disclosure", page.Code, page.Body.String())
	}
	for _, text := range []string{"Buy a fixed term", "Bitcoin / Lightning", "One month ·", "awaiting the shared"} {
		if strings.Contains(page.Body.String(), text) {
			t.Fatalf("disabled purchase option exposed: %s", text)
		}
	}
	for _, tc := range []struct {
		mode, consent, provider, term string
		enabled                       bool
		want                          int
	}{
		{"recurring", "", "stripe", "monthly", true, 400},
		{"recurring", "yes", "opennode", "annual", true, 400},
		{"recurring", "yes", "stripe", "monthly", false, 400},
		{"unknown", "yes", "stripe", "monthly", true, 400},
		{"", "", "stripe", "monthly", true, 503},
		{"fixed_term", "", "opennode", "annual", true, 503},
		{"recurring", "yes", "stripe", "monthly", true, 303},
		{"recurring", "yes", "stripe", "annual", true, 303},
	} {
		server.config.RecurringMembershipEnabled = tc.enabled
		form := url.Values{"csrf": {csrf}, "request_id": {"recurring-membership-request"}, "billing_mode": {tc.mode}, "renewal_consent": {tc.consent}, "payment_provider": {tc.provider}, "term": {tc.term}, "quote_expires_at": {time.Now().UTC().Add(commerceQuoteTTL).Format(time.RFC3339)}, "person_id": {"forged-person"}, "amount_cents": {"1"}}
		r := httptest.NewRequest("POST", "/account/membership/checkout", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(cookie)
		out := httptest.NewRecorder()
		server.Routes().ServeHTTP(out, r)
		if out.Code != tc.want {
			t.Fatal(tc, out.Code, out.Body.String())
		}
	}
	if len(received) != 2 || received[0].BillingMode != "recurring" || received[0].PersonID != user.PersonID || received[0].AmountCents != 2100 || received[1].AmountCents != 21000 || received[1].ProductCode != openAccessAnnualProduct {
		t.Fatal("recurring request not server scoped", received)
	}
	for _, path := range []string{"/p/example/purchase", "/p/example/open-access/checkout"} {
		out := httptest.NewRecorder()
		server.Routes().ServeHTTP(out, httptest.NewRequest("POST", path, nil))
		if out.Code != http.StatusServiceUnavailable {
			t.Fatalf("disabled legacy purchase %s returned %d", path, out.Code)
		}
	}
	if member, err := store.HasMembershipAccess(context.Background(), user.PersonID, time.Now()); err != nil || member {
		t.Fatal("checkout granted unverified access", member, err)
	}
	server.config.RecurringMembershipEnabled = false
	page = httptest.NewRecorder()
	server.Routes().ServeHTTP(page, get)
	if strings.Contains(page.Body.String(), "renewal_consent") {
		t.Fatal("disabled recurring form exposed")
	}
}
