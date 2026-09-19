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
)

func TestSendEmailTestUsesVerifiedWriterAddressWithoutOpenTracker(t *testing.T) {
	var delivered transactionalEmailRequest
	mailer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer transactional-secret" || r.Header.Get("Idempotency-Key") == "" {
			t.Errorf("mailer headers = %#v", r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&delivered); err != nil {
			t.Errorf("decode mail: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer mailer.Close()
	publication := testPublication()
	server := NewServer(ServerConfig{
		BaseURL: "https://insider.example", TransactionalEndpoint: mailer.URL, TransactionalToken: "transactional-secret",
	}, NewMemoryStore(publication), log.New(io.Discard, "", 0))
	cookieWriter := httptest.NewRecorder()
	server.sessions.Create(cookieWriter, &User{Author: Author{PersonID: "writer", Name: "Writer"}, Email: "writer@example.com", Roles: []string{"insider-writer"}})
	cookie := cookieWriter.Result().Cookies()[0]
	probe := httptest.NewRequest(http.MethodGet, "/", nil)
	probe.AddCookie(cookie)
	_, csrf := server.sessions.Current(probe)
	form := url.Values{"csrf": {csrf}, "request_id": {"email-test-request-1"}}
	request := httptest.NewRequest(http.MethodPost, "/studio/articles/"+publication.ID+"/email/test", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || !strings.Contains(response.Header().Get("Location"), "Test+email+queued") {
		t.Fatalf("send test = %d %q: %s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	server.processTransactionalEmails(context.Background(), 10)
	if delivered.Kind != "insider.editorial_test" || delivered.Recipient.Email != "writer@example.com" || !strings.HasPrefix(delivered.Subject, "[TEST] ") {
		t.Fatalf("delivered test = %#v", delivered)
	}
	if strings.Contains(delivered.HTML, "/o/.gif") || strings.Contains(delivered.HTML, "insider.email_open") {
		t.Fatal("editorial test included an open tracker")
	}
}
