package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestMemoryCampaignCancellationIsDurable(t *testing.T) {
	testCampaignCancellationIsDurable(t, NewMemoryStore())
}
func TestPostgresCampaignCancellationIsDurable(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testCampaignCancellationIsDurable(t, store)
}
func testCampaignCancellationIsDurable(t *testing.T, store Store) {
	ctx := context.Background()
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "cancel-mail-" + randomID()
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		defer pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID)
	}
	subscriber, err := store.GetOrCreateSubscriber(ctx, "cancel-"+randomID()+"@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: time.Now().UTC()}
	if err = store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	_, err = store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: time.Now().UTC(), Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.CancelDelivery(ctx, publication.ID, DestinationEmail); err != nil {
		t.Fatal(err)
	}
	if err = store.CancelDelivery(ctx, publication.ID, DestinationEmail); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.PendingMailerSuppressions(ctx, time.Now().UTC().Add(time.Second), 100)
	key := campaignJobKey(delivery.ID, subscriber.ID)
	found := 0
	for _, job := range jobs {
		if job.JobKey == key {
			found++
		}
	}
	if err != nil || found != 1 {
		t.Fatalf("durable unique marker: %#v %v", jobs, err)
	}
	if err = store.FinishMailerSuppression(ctx, key, time.Now().UTC(), "unavailable"); err != nil {
		t.Fatal(err)
	}
	jobs, err = store.PendingMailerSuppressions(ctx, time.Now().UTC().Add(time.Hour), 100)
	found = 0
	for _, job := range jobs {
		if job.JobKey == key && job.Attempts == 1 {
			found++
		}
	}
	if err != nil || found != 1 {
		t.Fatalf("retry disappeared: %#v %v", jobs, err)
	}
	if err = store.FinishMailerSuppression(ctx, key, time.Now().UTC(), ""); err != nil {
		t.Fatal(err)
	}
	if err = store.FinishMailerSuppression(ctx, key, time.Now().UTC(), "late failure"); err != nil {
		t.Fatal(err)
	}
	jobs, err = store.PendingMailerSuppressions(ctx, time.Now().UTC().Add(time.Hour), 100)
	for _, job := range jobs {
		if job.JobKey == key {
			t.Fatal("late failure reopened acknowledged marker")
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestMailerSuppressionWorkerRequiresAcknowledgement(t *testing.T) {
	calls := 0
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPut || r.URL.Path != "/suppression" {
			t.Error("wrong suppression route")
		}
		var body struct{ Scope, Key string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Scope != "job" || body.Key != "insider:campaign:one:reader" {
			t.Errorf("invalid marker %#v", body)
		}
		if calls == 1 {
			_, _ = w.Write([]byte(`{"success":false,"code":400}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer queue.Close()
	store := NewMemoryStore()
	key := "insider:campaign:one:reader"
	store.mailerSuppressions[key] = &MailerSuppression{JobKey: key, AvailableAt: time.Now().UTC()}
	server := NewServer(ServerConfig{MailerEndpoint: queue.URL, MailerSecret: "secret", MailerFrom: "insider@example.com", MailerDomain: "example.com"}, store, log.New(io.Discard, "", 0))
	server.processMailerSuppressions(context.Background(), 10)
	if store.mailerSuppressions[key].AcknowledgedAt != nil || calls != 1 {
		t.Fatal("false success acknowledged")
	}
	store.mailerSuppressions[key].AvailableAt = time.Now().UTC().Add(-time.Second)
	server.processMailerSuppressions(context.Background(), 10)
	if store.mailerSuppressions[key].AcknowledgedAt == nil || calls != 2 {
		t.Fatal("successful retry not recorded")
	}
}
