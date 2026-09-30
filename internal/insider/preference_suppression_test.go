package insider

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestMemoryPreferenceStopsFrozenCampaigns(t *testing.T) {
	testPreferenceStopsFrozenCampaigns(t, NewMemoryStore())
}
func TestPostgresPreferenceStopsFrozenCampaigns(t *testing.T) {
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
	testPreferenceStopsFrozenCampaigns(t, store)
}
func testPreferenceStopsFrozenCampaigns(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	subscriber, err := store.GetOrCreateSubscriber(ctx, "preference-"+randomID()+"@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	for i := range preferences {
		if preferences[i].Stream == SeriesDeepDives.NewsletterStream() || preferences[i].Stream == SeriesPodcasts.NewsletterStream() {
			preferences[i].Status = SubscriptionSubscribed
		}
	}
	save := func(pause *time.Time) {
		t.Helper()
		if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, pause, "test", now); err != nil {
			t.Fatal(err)
		}
	}
	save(nil)
	freeze := func(stream string) string {
		t.Helper()
		publication := testPublication()
		publication.ID = ""
		publication.Slug = "preference-" + randomID()
		if err := store.Save(ctx, publication); err != nil {
			t.Fatal(err)
		}
		if pg, ok := store.(*PostgresStore); ok {
			t.Cleanup(func() { _, _ = pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID) })
		}
		delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
		if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
			t.Fatal(err)
		}
		_, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{stream}, DeliveryMode: DeliveryAsPublished, FrozenAt: now, Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}})
		if err != nil {
			t.Fatal(err)
		}
		return campaignJobKey(delivery.ID, subscriber.ID)
	}
	check := func(key string, want bool) {
		t.Helper()
		allowed, err := store.MailerJobAllowed(ctx, key)
		if err != nil || allowed != want {
			t.Fatalf("allowed=%v want=%v err=%v", allowed, want, err)
		}
	}
	deep := freeze(SeriesDeepDives.NewsletterStream())
	podcast := freeze(SeriesPodcasts.NewsletterStream())
	check(deep, true)
	check(podcast, true)
	for i := range preferences {
		if preferences[i].Stream == SeriesDeepDives.NewsletterStream() {
			preferences[i].Status = SubscriptionUnsubscribed
		}
	}
	save(nil)
	check(deep, false)
	check(podcast, true)
	// A recipient selected before unsubscribe but frozen afterwards is stopped too.
	stale := freeze(SeriesDeepDives.NewsletterStream())
	check(stale, false)
	pause := now.Add(time.Hour)
	save(&pause)
	check(podcast, false)
	for i := range preferences {
		if preferences[i].Stream == SeriesDeepDives.NewsletterStream() {
			preferences[i].Status = SubscriptionSubscribed
		}
	}
	save(nil)
	check(deep, false)
	check(podcast, false)
	check(stale, false)
	fresh := freeze(SeriesDeepDives.NewsletterStream())
	check(fresh, true)
	jobs, err := store.PendingMailerSuppressions(ctx, now.Add(time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, job := range jobs {
		found[job.JobKey] = true
	}
	if !found[deep] || !found[podcast] || !found[stale] || found[fresh] {
		t.Fatalf("missing or excessive durable stop requests: %#v", found)
	}
}
