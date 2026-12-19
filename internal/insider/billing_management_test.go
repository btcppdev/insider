package insider

import (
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

func TestAccountBillingAndCancellation(t *testing.T) {
	requests := []billingRequest{}
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("missing service auth")
		}
		var in billingRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if in.PersonID != "reader-account" {
			t.Error("browser chose account", in.PersonID)
		}
		if strings.HasSuffix(r.URL.Path, "/status") {
			status := billingStatus{CheckoutID: "checkout-1", ProductCode: monthlyMembershipProduct, Revision: 4}
			status.Subscription.State = "active"
			status.Subscription.PeriodEnd = time.Now().Add(24 * time.Hour).Unix()
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		requests = append(requests, in)
		if r.Header.Get("Idempotency-Key") != in.RequestID {
			t.Error("missing stable key")
		}
		if len(requests) == 1 {
			w.WriteHeader(202)
			_, _ = io.WriteString(w, `{"request_id":"cancel-1","state":"pending"}`)
		} else {
			_, _ = io.WriteString(w, `{"request_id":"cancel-1","state":"confirmed"}`)
		}
	}))
	defer commerce.Close()
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev", BitcoinPlusPlus: "https://btcpp.dev/", CommerceManagementEndpoint: commerce.URL + "/subscriptions", CommerceToken: "secret", TrackingSecret: []byte("test-secret")}, NewMemoryStore(), log.New(io.Discard, "", 0))
	recorder := httptest.NewRecorder()
	server.sessions.Create(recorder, &User{Author: Author{PersonID: "reader-account", Name: "Reader"}, Email: "reader@example.test"})
	cookie := recorder.Result().Cookies()[0]
	get := httptest.NewRequest("GET", "/account", nil)
	get.AddCookie(cookie)
	_, csrf := server.sessions.Current(get)
	page := httptest.NewRecorder()
	server.Routes().ServeHTTP(page, get)
	if page.Code != 200 || !strings.Contains(page.Body.String(), "Cancel renewal after") || strings.Contains(page.Body.String(), "Bearer secret") {
		t.Fatal(page.Code, page.Body.String())
	}
	if !strings.Contains(page.Body.String(), `href="https://btcpp.dev/dashboard/payment-methods?from=insider"`) {
		t.Fatal("missing shared card management link")
	}
	form := url.Values{"csrf": {csrf}, "person_id": {"attacker-chosen"}, "request_id": {"cancel-1"}, "checkout_id": {"checkout-1"}, "product_code": {monthlyMembershipProduct}, "revision": {"4"}, "period_end": {"1999999999"}}
	post := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/account/membership/cancel", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		out := httptest.NewRecorder()
		server.Routes().ServeHTTP(out, req)
		return out
	}
	form.Set("csrf", "wrong")
	if out := post(); out.Code != 400 || len(requests) != 0 {
		t.Fatal("CSRF allowed mutation", out.Code)
	}
	form.Set("csrf", csrf)
	first := post()
	if first.Code != 200 || !strings.Contains(first.Body.String(), "Check cancellation status") || !strings.Contains(first.Body.String(), `value="cancel-1"`) {
		t.Fatal("pending retry", first.Code, first.Body.String())
	}
	second := post()
	if second.Code != 200 || !strings.Contains(second.Body.String(), "Renewal cancelled") || strings.Contains(second.Body.String(), "Check cancellation status") {
		t.Fatal("confirmation", second.Code, second.Body.String())
	}
	if len(requests) != 2 || requests[0] != requests[1] {
		t.Fatal("retry changed instruction", requests)
	}
}

func TestBillingRedirectDoesNotForwardCredential(t *testing.T) {
	redirected := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected++ }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 307) }))
	defer source.Close()
	server := NewServer(ServerConfig{CommerceManagementEndpoint: source.URL, CommerceToken: "secret"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	var status billingStatus
	req := httptest.NewRequest("GET", "/", nil)
	if _, err := server.billingAPI(req.Context(), "status", billingRequest{PersonID: "reader"}, &status); err == nil || redirected != 0 {
		t.Fatal("followed credential redirect", err, redirected)
	}
}
