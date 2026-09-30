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

func TestSubscriptionHTTPRequiresConfirmationAndActivatesOnlyRequestedStream(t *testing.T) {
	var emailRequest directMailerJob
	mailbox := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertDirectMailerAuth(t, r, "mail-secret")
		if err := json.NewDecoder(r.Body).Decode(&emailRequest); err != nil {
			t.Errorf("decode mail request: %v", err)
		}
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer mailbox.Close()

	store := NewMemoryStore()
	server := NewServer(ServerConfig{
		BaseURL: "https://insider.example", BitcoinPlusPlus: "https://btcpp.example",
		MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerEndpoint: mailbox.URL, MailerSecret: "mail-secret",
	}, store, log.New(io.Discard, "", 0))
	form := url.Values{"email": {"Reader@Example.COM"}, "stream": {SeriesDeepDives.NewsletterStream()}}
	request := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("subscribe status = %d, body=%s", response.Code, response.Body.String())
	}
	server.processTransactionalEmails(context.Background(), 10)
	if !strings.HasPrefix(emailRequest.JobKey, "insider:insider-subscription-confirmation:") || emailRequest.To != "reader@example.com" {
		t.Fatalf("transactional email = %#v", emailRequest)
	}
	if !strings.Contains(emailRequest.HTML, "Memberships and purchases never imply newsletter consent") {
		t.Fatal("confirmation email does not explain the consent boundary")
	}
	subscriber := store.subscribers[store.subscriberEmails["reader@example.com"]]
	if subscriber == nil || subscriber.Active(server.sessions.now()) {
		t.Fatalf("unconfirmed subscriber = %#v", subscriber)
	}
	for _, preference := range subscriber.Preferences {
		if preference.Status != SubscriptionNeverSelected {
			t.Fatalf("request implied consent for %s: %s", preference.Stream, preference.Status)
		}
	}

	confirmationURL := firstHTTPURL(emailRequest.Text)
	if confirmationURL == "" {
		t.Fatalf("confirmation URL missing from %q", emailRequest.Text)
	}
	parsed, err := url.Parse(confirmationURL)
	if err != nil {
		t.Fatal(err)
	}
	confirmation := httptest.NewRequest(http.MethodGet, parsed.RequestURI(), nil)
	confirmed := httptest.NewRecorder()
	server.Routes().ServeHTTP(confirmed, confirmation)
	if confirmed.Code != http.StatusSeeOther {
		t.Fatalf("confirm status = %d, body=%s", confirmed.Code, confirmed.Body.String())
	}
	sessionRequest := httptest.NewRequest(http.MethodGet, "/account", nil)
	for _, cookie := range confirmed.Result().Cookies() {
		sessionRequest.AddCookie(cookie)
	}
	confirmedUser, _ := server.sessions.Current(sessionRequest)
	if confirmedUser == nil || confirmedUser.SubscriberID != subscriber.ID {
		t.Fatal("confirmation session is not linked to its subscriber")
	}
	preferenceLocation := confirmed.Header().Get("Location")
	if !strings.HasPrefix(preferenceLocation, "/preferences/") {
		t.Fatalf("preference redirect = %q", preferenceLocation)
	}
	subscriber = store.subscribers[subscriber.ID]
	for _, preference := range subscriber.Preferences {
		want := SubscriptionNeverSelected
		if preference.Stream == SeriesDeepDives.NewsletterStream() {
			want = SubscriptionSubscribed
		}
		if preference.Status != want {
			t.Errorf("%s status = %s, want %s", preference.Stream, preference.Status, want)
		}
	}

	preferenceURL, _ := url.Parse(preferenceLocation)
	preferenceGet := httptest.NewRequest(http.MethodGet, preferenceURL.RequestURI(), nil)
	preferenceResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(preferenceResponse, preferenceGet)
	if preferenceResponse.Code != http.StatusOK || !strings.Contains(preferenceResponse.Body.String(), "Choose your signal") {
		t.Fatalf("preferences status = %d, body=%s", preferenceResponse.Code, preferenceResponse.Body.String())
	}

	preferenceForm := url.Values{
		"streams": {SeriesDeepDives.NewsletterStream(), SeriesPodcasts.NewsletterStream()},
		"delivery." + SeriesDeepDives.NewsletterStream(): {string(DeliveryWeeklyDigest)},
		"delivery." + SeriesPodcasts.NewsletterStream():  {string(DeliveryAsPublished)},
		"pause": {"7_days"}, "action": {"save"},
	}
	preferencePost := httptest.NewRequest(http.MethodPost, preferenceURL.Path, strings.NewReader(preferenceForm.Encode()))
	preferencePost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	preferenceUpdate := httptest.NewRecorder()
	server.Routes().ServeHTTP(preferenceUpdate, preferencePost)
	if preferenceUpdate.Code != http.StatusSeeOther {
		t.Fatalf("preference update status = %d, body=%s", preferenceUpdate.Code, preferenceUpdate.Body.String())
	}
	subscriber = store.subscribers[subscriber.ID]
	if subscriber.PausedUntil == nil {
		t.Fatal("pause was not saved")
	}
	byStream := make(map[string]SubscriptionPreference)
	for _, preference := range subscriber.Preferences {
		byStream[preference.Stream] = preference
	}
	if byStream[SeriesDeepDives.NewsletterStream()].DeliveryMode != DeliveryWeeklyDigest || byStream[SeriesPodcasts.NewsletterStream()].Status != SubscriptionSubscribed {
		t.Fatalf("saved preferences = %#v", byStream)
	}
}

func TestSubscriptionHTTPRejectsInvalidStreamWithoutCreatingSubscriber(t *testing.T) {
	store := NewMemoryStore()
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", DemoMode: true}, store, log.New(io.Discard, "", 0))
	form := url.Values{"email": {"reader@example.com"}, "stream": {"insider.everything"}}
	request := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", response.Code)
	}
	if len(store.subscribers) != 0 {
		t.Fatal("invalid stream created a subscriber")
	}
}

func firstHTTPURL(text string) string {
	for _, field := range strings.Fields(text) {
		if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") {
			return field
		}
	}
	return ""
}
