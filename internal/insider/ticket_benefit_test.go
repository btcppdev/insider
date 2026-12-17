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

func TestAccountTicketBenefit(t *testing.T) {
	status := "available"
	person := ""
	token := ""
	responseStatus := 200
	benefit := ticketBenefit{Status: status, Code: "INSIDER-0123456789ABCDEF", EndsAt: time.Now().AddDate(1, 0, 0), Events: []ticketBenefitEvent{{Name: "bitcoin++ Europe", Date: "April 8–10, 2027", Path: "/insider/ticket-benefit/" + randomUUID()}}}
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/insider/ticket-benefit" || r.Method != "POST" {
			t.Error("wrong benefit endpoint", r.URL.Path, r.Method)
		}
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		person = in["person_id"]
		token = r.Header.Get("Authorization")
		w.WriteHeader(responseStatus)
		benefit.Status = status
		json.NewEncoder(w).Encode(benefit)
	}))
	defer commerce.Close()
	s := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev", CommerceCheckoutEndpoint: commerce.URL + "/api/internal/insider/checkouts", CommerceToken: "service-test"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	cookie, _, user := checkoutTestSession(s)
	render := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/account?person_id=someone-else", nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		return w
	}
	w := render()
	if w.Code != 200 || person != user.PersonID || token != "Bearer service-test" || !strings.Contains(w.Body.String(), benefit.Code) || !strings.Contains(w.Body.String(), "https://btcpp.dev"+benefit.Events[0].Path) {
		t.Fatal("available benefit failed", w.Code, person, w.Body.String())
	}
	for _, state := range []string{"used", "expired", "excluded", "none", "revoked"} {
		status = state
		w = render()
		if w.Code != 200 || strings.Contains(w.Body.String(), benefit.Code) {
			t.Fatal("unavailable code exposed", state, w.Code)
		}
	}
	responseStatus = 503
	w = render()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "event benefit is temporarily unavailable") {
		t.Fatal("benefit outage broke account")
	}
	responseStatus = 404
	w = render()
	if w.Code != 200 || strings.Contains(w.Body.String(), "event benefit is temporarily unavailable") {
		t.Fatal("old commerce broke account")
	}
	responseStatus = 200
	status = "available"
	benefit.Events[0].Path = "//evil.example/claim"
	if b, _ := s.loadTicketBenefit(context.Background(), user.PersonID); b != nil {
		t.Fatal("external claim URL accepted")
	}
}
