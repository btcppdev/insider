package insider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestMemoryEmailPayloadLeaseAndRetry(t *testing.T) {
	testEmailPayloadLeaseAndRetry(t, NewMemoryStore())
}
func TestPostgresEmailPayloadLeaseAndRetry(t *testing.T) {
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
	testEmailPayloadLeaseAndRetry(t, store)
}
func testEmailPayloadLeaseAndRetry(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "frozen-email-" + randomID()
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	if postgres, ok := store.(*PostgresStore); ok {
		defer postgres.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID)
	}
	until := time.Now().UTC().Add(time.Minute)
	claim := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryProcessing, LeasedBy: "worker", Attempts: 1, LeaseUntil: &until, IdempotencyKey: randomUUID(), AvailableAt: time.Now().UTC(), MaxAttempts: 5}
	if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{claim}); err != nil {
		t.Fatal(err)
	}
	original := json.RawMessage(`{"subject":"Original","body":"Original text"}`)
	frozen, err := store.FreezeEmailPayload(ctx, claim, original)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]string
	if err = json.Unmarshal(frozen, &object); err != nil || object["subject"] != "Original" {
		t.Fatalf("snapshot: %s %v", frozen, err)
	}
	changed := json.RawMessage(`{"subject":"Edited"}`)
	stale := *claim
	stale.Attempts--
	if _, err = store.FreezeEmailPayload(ctx, &stale, changed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale attempt accepted: %v", err)
	}
	recovered, err := store.FreezeEmailPayload(ctx, claim, changed)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(recovered, &object); err != nil || object["subject"] != "Original" {
		t.Fatalf("retry changed snapshot: %s %v", recovered, err)
	}
	claim.Payload = changed
	claim.Status = DeliveryFailed
	if err = store.UpdateDelivery(ctx, claim); err != nil {
		t.Fatal(err)
	}
	rows, err := store.Deliveries(ctx, publication.ID)
	if err != nil || len(rows) != 1 {
		t.Fatalf("reload: %v", err)
	}
	if err = json.Unmarshal(rows[0].Payload, &object); err != nil || object["subject"] != "Original" {
		t.Fatalf("completion overwrote snapshot: %s", rows[0].Payload)
	}
	if _, err = store.FreezeEmailPayload(ctx, claim, changed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("completed lease accepted: %v", err)
	}
	// A canceled delivery cannot start provider I/O using its former claim.
	claim.Status = DeliveryProcessing
	claim.LeaseUntil = &until
	if err = store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{claim}); err != nil {
		t.Fatal(err)
	}
	if err = store.CancelDelivery(ctx, publication.ID, DestinationEmail); err != nil {
		t.Fatal(err)
	}
	if _, err = store.FreezeEmailPayload(ctx, claim, changed); !errors.Is(err, ErrNotFound) {
		t.Fatalf("canceled lease accepted: %v", err)
	}
}
