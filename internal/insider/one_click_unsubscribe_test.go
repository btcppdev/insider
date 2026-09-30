package insider

import (
	"bytes"
	"context"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMemoryOneClickUnsubscribe(t *testing.T) { testOneClickUnsubscribe(t, NewMemoryStore()) }
func TestPostgresOneClickUnsubscribe(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	if err = store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testOneClickUnsubscribe(t, store)
}
func testOneClickUnsubscribe(t *testing.T, store Store) {
	ctx := context.Background()
	now := time.Now().UTC()
	subscriber, err := store.GetOrCreateSubscriber(ctx, "one-click-"+randomID()+"@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		saved, err := store.SubscriberByID(ctx, subscriber.ID)
		if err != nil {
			t.Error(err)
			return
		}
		for i := range saved.Preferences {
			if saved.Preferences[i].Status == SubscriptionSubscribed {
				saved.Preferences[i].Status = SubscriptionUnsubscribed
			}
		}
		if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, saved.Preferences, nil, "test-cleanup", time.Now().UTC()); err != nil {
			t.Error(err)
		}
	})
	prefs := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	for i := range prefs {
		if prefs[i].Stream == SeriesDeepDives.NewsletterStream() || prefs[i].Stream == SeriesPodcasts.NewsletterStream() {
			prefs[i].Status = SubscriptionSubscribed
		}
	}
	if err = store.SaveSubscriberPreferences(ctx, subscriber.ID, prefs, nil, "test", now); err != nil {
		t.Fatal(err)
	}
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "one-click-" + randomID()
	if err = store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		t.Cleanup(func() { _, _ = pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID) })
	}
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
	if err = store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	audience, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: now, Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}})
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("unsubscribe-test-secret")
	server := NewServer(ServerConfig{BaseURL: "https://insider.example.com", TrackingSecret: secret}, store, log.New(io.Discard, "", 0))
	token := signedSubscriberLink(secret, subscriberLinkUnsubscribe, subscriber.ID, delivery.ID, now.Add(time.Hour))
	send := func(method, raw, contentType, body string) int {
		t.Helper()
		req := httptest.NewRequest(method, "/unsubscribe/"+raw, strings.NewReader(body))
		req.Header.Set("Content-Type", contentType)
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, req)
		if response.Header().Get("Location") != "" {
			t.Fatal("one-click redirected")
		}
		return response.Code
	}
	check := func(unsubscribed bool) {
		t.Helper()
		saved, err := store.SubscriberByID(ctx, subscriber.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, pref := range saved.Preferences {
			if pref.Stream == SeriesDeepDives.NewsletterStream() {
				want := SubscriptionSubscribed
				if unsubscribed {
					want = SubscriptionUnsubscribed
				}
				if pref.Status != want {
					t.Fatalf("deep dives status %s want %s", pref.Status, want)
				}
			}
			if pref.Stream == SeriesPodcasts.NewsletterStream() && pref.Status != SubscriptionSubscribed {
				t.Fatal("unrelated stream changed")
			}
		}
	}
	if code := send(http.MethodGet, token, "", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET=%d", code)
	}
	check(false)
	if code := send(http.MethodPost, token, "application/x-www-form-urlencoded", "wrong=value"); code != http.StatusBadRequest {
		t.Fatalf("bad body=%d", code)
	}
	check(false)
	for _, invalid := range []string{token + "x", signedSubscriberLink(secret, subscriberLinkPreferences, subscriber.ID, "", now.Add(time.Hour)), signedSubscriberLink(secret, subscriberLinkUnsubscribe, subscriber.ID, delivery.ID, now.Add(-time.Hour))} {
		if code := send(http.MethodPost, invalid, "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click"); code != http.StatusGone {
			t.Fatalf("invalid token=%d", code)
		}
	}
	check(false)
	if code := send(http.MethodPost, token, "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click"); code != http.StatusOK {
		t.Fatalf("unsubscribe=%d", code)
	}
	check(true)
	var multipartBody bytes.Buffer
	writer := multipart.NewWriter(&multipartBody)
	_ = writer.WriteField("List-Unsubscribe", "One-Click")
	_ = writer.Close()
	if code := send(http.MethodPost, token, writer.FormDataContentType(), multipartBody.String()); code != http.StatusOK {
		t.Fatalf("multipart replay=%d", code)
	}
	check(true)
	if allowed, err := store.MailerJobAllowed(ctx, campaignJobKey(delivery.ID, subscriber.ID)); err != nil || allowed {
		t.Fatalf("queued message not stopped: %v %v", allowed, err)
	}
	publisher := Publisher{BaseURL: "https://insider.example.com", Mailer: testCampaignMailer("http://localhost:1")}
	manifest := publisher.campaignPayload(publication, delivery, audience, secret)
	if len(manifest.Jobs) != 1 || !strings.HasPrefix(manifest.Jobs[0].UnsubscribeURL, "https://insider.example.com/unsubscribe/") {
		t.Fatal("mailer job lacks one-click URL")
	}
}
