package insider

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMemoryDeletedNewsletterLinks(t *testing.T) { testDeletedNewsletterLinks(t, NewMemoryStore()) }
func TestPostgresDeletedNewsletterLinks(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testDeletedNewsletterLinks(t, store)
}
func testDeletedNewsletterLinks(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	person := randomUUID()
	subscriber, err := store.GetOrCreateSubscriber(ctx, person+"@example.com", person)
	if err != nil {
		t.Fatal(err)
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	for i := range preferences {
		preferences[i].Status = SubscriptionSubscribed
	}
	if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, nil, "link-test", now); err != nil {
		t.Fatal(err)
	}
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "deleted-links-" + randomUUID()
	publication.Status = StatusPublished
	publication.Access = AccessSubscribers
	publication.PublicAt = nil
	publication.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
	if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: publication.EmailStreams, DeliveryMode: DeliveryAsPublished, FrozenAt: now, Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}}); err != nil {
		t.Fatal(err)
	}
	secret := []byte("deleted-link-test-secret")
	server := NewServer(ServerConfig{TrackingSecret: secret}, store, log.New(io.Discard, "", 0))
	send := func(method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, request)
		return response
	}
	preferencePath := "/preferences/" + url.PathEscape(signedSubscriberLink(secret, subscriberLinkPreferences, subscriber.ID, "", now.Add(time.Hour)))
	articlePath := "/auth/subscriber?token=" + url.QueryEscape(signedSubscriberLink(secret, subscriberLinkArticle, subscriber.ID, publication.ID, now.Add(time.Hour)))
	unsubscribePath := "/unsubscribe/" + url.PathEscape(signedSubscriberLink(secret, subscriberLinkUnsubscribe, subscriber.ID, delivery.ID, now.Add(time.Hour)))
	if response := send("GET", preferencePath, ""); response.Code != 200 {
		t.Fatalf("live preferences: %d", response.Code)
	}
	if response := send("GET", articlePath, ""); response.Code != 303 || len(response.Result().Cookies()) == 0 {
		t.Fatalf("live article access: %d", response.Code)
	}
	trackingPaths := []string{"/o/" + OpenTrackingToken(secret, publication.ID, subscriber.ID) + ".gif", "/o/" + OpenTrackingToken(secret, publication.ID, person) + ".gif", "/o/" + OpenTrackingToken(secret, publication.ID, randomUUID()) + ".gif"}
	for _, path := range trackingPaths {
		if response := send("GET", path, ""); response.Code != 200 {
			t.Fatal("tracking pixel failed")
		}
	}
	if stats, err := store.Stats(ctx, publication.ID); err != nil || stats.TotalOpens != 3 {
		t.Fatalf("initial tracking: %+v %v", stats, err)
	}
	raceCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	start := make(chan struct{})
	opened, deleted := make(chan error, 1), make(chan error, 1)
	go func() {
		<-start
		opened <- store.RecordOpen(raceCtx, OpenEvent{RecipientHash: trackingRecipientHash(subscriber.ID), TokenHash: "racing-" + person, PublicationID: publication.ID, OpenedAt: now})
	}()
	go func() {
		<-start
		deleted <- store.BeginAccountDeletion(raceCtx, person, "account-deleted:"+person, now)
	}()
	close(start)
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"GET", "POST"} {
		if response := send(method, preferencePath, "streams=insider.deep-dives"); response.Code != http.StatusGone {
			t.Fatalf("deleted preferences %s: %d", method, response.Code)
		}
	}
	if response := send("GET", articlePath, ""); response.Code != 303 || len(response.Result().Cookies()) != 0 {
		t.Fatalf("deleted article created session: %d", response.Code)
	}
	if response := send("POST", unsubscribePath, "List-Unsubscribe=One-Click"); response.Code != http.StatusGone {
		t.Fatalf("deleted unsubscribe changed preferences: %d", response.Code)
	}
	for _, path := range trackingPaths[:2] {
		if response := send("GET", path, ""); response.Code != 200 || response.Header().Get("Content-Type") != "image/gif" {
			t.Fatal("tracking response revealed deletion")
		}
	}
	if stats, err := store.Stats(ctx, publication.ID); err != nil || stats.TotalOpens != 1 || stats.UniqueOpens != 1 {
		t.Fatalf("deleted activity retained or restored: %+v %v", stats, err)
	}
}
