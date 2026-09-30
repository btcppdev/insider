package insider

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"testing"
	"time"
)

func TestPostgresDeletionRecoveryAfterInterruptedPayloadErasure(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	person := randomUUID()
	subscriber, err := store.GetOrCreateSubscriber(ctx, person+"@example.com", person)
	if err != nil {
		t.Fatal(err)
	}
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "deletion-recovery-" + randomUUID()
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
	if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: now, Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}}); err != nil {
		t.Fatal(err)
	}
	// Fail only the post-commit payload pass, after the pending ledger and queue
	// erasure markers are durable. This models an interrupted second phase.
	if _, err := store.pool.Exec(ctx, `CREATE FUNCTION test_interrupt_payload_erasure() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'synthetic cleanup interruption'; END $$`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = store.pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_interrupt_payload_erasure ON insider_deliveries; DROP FUNCTION IF EXISTS test_interrupt_payload_erasure()`)
	}()
	if _, err := store.pool.Exec(ctx, fmt.Sprintf(`CREATE TRIGGER test_interrupt_payload_erasure BEFORE UPDATE ON insider_deliveries FOR EACH ROW WHEN (NEW.id='%s'::uuid) EXECUTE FUNCTION test_interrupt_payload_erasure()`, delivery.ID)); err != nil {
		t.Fatal(err)
	}
	if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now); err == nil {
		t.Fatal("fixture did not interrupt cleanup")
	}
	if deleted, err := store.AccountDeleted(ctx, person); err != nil || !deleted {
		t.Fatalf("deletion intent not durable: %v %v", deleted, err)
	}
	if subscriber, err := store.SubscriberByID(ctx, subscriber.ID); err != nil || subscriber.Email != "" {
		t.Fatal("first cleanup phase did not commit")
	}
	pending, err := store.PendingAccountDeletions(ctx, now.Add(time.Minute), 1000)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, job := range pending {
		if job.PersonID == person {
			found = true
		}
	}
	if !found {
		t.Fatal("interrupted deletion not recoverable")
	}
	server := NewServer(ServerConfig{}, store, log.New(io.Discard, "", 0))
	recoveryAt := now.Add(time.Minute)
	server.processAccountDeletionRecovery(ctx, recoveryAt, 1000)
	var attempts int
	var available time.Time
	var cleaned, completed *time.Time
	if err := store.pool.QueryRow(ctx, `SELECT cleanup_attempts,cleanup_available_at,local_cleaned_at,completed_at FROM insider_account_deletions WHERE person_id=$1`, person).Scan(&attempts, &available, &cleaned, &completed); err != nil || attempts != 1 || !available.After(recoveryAt) || cleaned != nil || completed != nil {
		t.Fatalf("retry lost pending/backoff: attempts=%d cleaned=%v complete=%v err=%v", attempts, cleaned, completed, err)
	}
	if _, err := store.pool.Exec(ctx, `DROP TRIGGER test_interrupt_payload_erasure ON insider_deliveries; DROP FUNCTION test_interrupt_payload_erasure()`); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = OpenPostgres(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	server = NewServer(ServerConfig{}, store, log.New(io.Discard, "", 0))
	server.processAccountDeletionRecovery(ctx, available.Add(time.Second), 1000)
	if err := store.pool.QueryRow(ctx, `SELECT local_cleaned_at,completed_at FROM insider_account_deletions WHERE person_id=$1`, person).Scan(&cleaned, &completed); err != nil || cleaned == nil || completed != nil {
		t.Fatalf("restart recovery/completion: cleaned=%v complete=%v err=%v", cleaned, completed, err)
	}
	if err := store.RetryAccountDeletion(ctx, person, now); err != nil {
		t.Fatal(err)
	}
	pending, err = store.PendingAccountDeletions(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range pending {
		if job.PersonID == person {
			t.Fatal("stale retry revived locally cleaned job")
		}
	}
	erasures, err := store.PendingMailerErasures(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, job := range erasures {
		if job.JobKey == campaignJobKey(delivery.ID, subscriber.ID) {
			found = true
		}
	}
	if !found {
		t.Fatal("local recovery lost remote erasure obligation")
	}
}
