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
