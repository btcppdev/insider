package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func lifecycleFixture() BillingLifecycleEvent {
	event := BillingLifecycleEvent{SchemaVersion: 1, EventKind: "subscription_state", CheckoutID: randomUUID(), PersonID: randomUUID(), BuyerEmail: "reader@example.test", ProductCode: "insider.membership.monthly", Revision: 1, ObservedAt: time.Now().UTC().Truncate(time.Microsecond)}
	event.EventID = fmt.Sprintf("subscription:%s:1", event.CheckoutID)
	event.Subscription.State = "active"
	event.Subscription.ProviderStatus = "active"
	event.Subscription.PeriodStart = time.Now().Unix()
	event.Subscription.PeriodEnd = time.Now().AddDate(0, 1, 0).Unix()
	return event
}

func testLifecycleStore(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	event := lifecycleFixture()
	if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
		t.Fatal(err)
	}
	event.Revision = 3
	event.EventID = fmt.Sprintf("subscription:%s:3", event.CheckoutID)
	if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatal("skipped revision accepted", err)
	}
	event.Revision = 2
	event.EventID = fmt.Sprintf("subscription:%s:2", event.CheckoutID)
	event.Subscription.State = "cancelling"
	event.Subscription.CancelAtPeriodEnd = true
	for i := 0; i < 3; i++ {
		if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
			t.Fatal(err)
		}
	}
	changed := event
	changed.BuyerEmail = "other@example.test"
	if err := store.AcceptBillingLifecycle(ctx, changed, "https://beta.btcpp.dev"); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatal("conflicting replay accepted", err)
	}
	event.Revision = 3
	event.EventID = fmt.Sprintf("subscription:%s:3", event.CheckoutID)
	event.Subscription.ProviderStatus = "canceled"
	event.Subscription.State = "cancelled"
	if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.ClaimTransactionalEmails(ctx, "lifecycle-test", time.Now().Add(time.Minute), time.Minute, 100)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, job := range jobs {
		if job.Message.IdempotencyKey == fmt.Sprintf("subscription:%s:2:cancellation", event.CheckoutID) {
			count++
			if job.Message.Kind != "insider.subscription_cancellation" || job.Message.Recipient.Email != event.BuyerEmail {
				t.Fatal("incorrect cancellation message", job)
			}
			if !strings.Contains(job.Message.Text, "https://beta.btcpp.dev/account") || !strings.Contains(job.Message.HTML, "https://beta.btcpp.dev/account") {
				t.Fatal("cancellation did not use the configured account origin")
			}
			accepted := time.Now().UTC()
			job.State, job.AcceptedAt = transactionalEmailSent, &accepted
			if err := store.UpdateTransactionalEmail(ctx, job); err != nil {
				t.Fatal(err)
			}
		}
	}
	if count != 1 {
		t.Fatal("expected exactly one cancellation email", count)
	}
	if member, err := store.HasMembershipAccess(ctx, event.PersonID, time.Now()); err != nil || member {
		t.Fatal("billing observations granted reading access", member, err)
	}
	if err := store.BeginAccountDeletion(ctx, event.PersonID, "account-deleted:"+event.PersonID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	event.Revision++
	event.EventID = fmt.Sprintf("subscription:%s:%d", event.CheckoutID, event.Revision)
	event.Subscription.State = "active"
	event.Subscription.CancelAtPeriodEnd = false
	if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
		t.Fatal("late lifecycle event should be acknowledged after deletion", err)
	}
	switch s := store.(type) {
	case *MemoryStore:
		if len(s.billingLifecycle[event.CheckoutID]) != 3 {
			t.Fatal("late lifecycle event persisted after deletion")
		}
		for _, old := range s.billingLifecycle[event.CheckoutID] {
			if old.BuyerEmail != "" {
				t.Fatal("deleted lifecycle email retained")
			}
		}
	case *PostgresStore:
		var count, withEmail int
		if err := s.pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE payload->>'buyer_email'<>'') FROM insider_billing_lifecycle WHERE checkout_id=$1`, event.CheckoutID).Scan(&count, &withEmail); err != nil || count != 3 || withEmail != 0 {
			t.Fatal("lifecycle erasure or late-event handling failed", count, withEmail, err)
		}
	}
}

func TestBillingLifecycleMemory(t *testing.T) { testLifecycleStore(t, NewMemoryStore()) }
func TestBillingLifecyclePostgres(t *testing.T) {
	url := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL not set")
	}
	store, err := openTestPostgres(t, context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testLifecycleStore(t, store)
	// A conflicting email row must roll the event transaction back. A retry must
	// still hit the same conflict, rather than falsely acknowledging acceptance.
	ctx := context.Background()
	event := lifecycleFixture()
	event.Subscription.State = "cancelling"
	event.Subscription.CancelAtPeriodEnd = true
	job := lifecycleMail(event, nil, "https://beta.btcpp.dev")
	job.Message.Subject = "conflicting content"
	if _, err := store.EnqueueTransactionalEmail(ctx, job); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, err := store.pool.Exec(ctx, `UPDATE insider_transactional_email_outbox SET state='sent',accepted_at=now(),lease_until=NULL,leased_by='' WHERE id=$1 AND state<>'sent'`, job.ID)
		if err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < 2; i++ {
		if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); !errors.Is(err, ErrOpenAccessConflict) {
			t.Fatal("mail conflict acknowledged", err)
		}
	}
	var count int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_billing_lifecycle WHERE checkout_id=$1`, event.CheckoutID).Scan(&count); err != nil || count != 0 {
		t.Fatal("event committed without email", count, err)
	}
}

func TestBillingLifecycleHTTP(t *testing.T) {
	store := NewMemoryStore()
	server := NewServer(ServerConfig{CommerceFulfillmentToken: "secret"}, store, log.New(io.Discard, "", 0))
	event := lifecycleFixture()
	event.Subscription.CancelAtPeriodEnd = true
	event.Subscription.State = "cancelling"
	for _, tc := range []struct {
		token, key string
		want       int
	}{{"", "", 401}, {"secret", "wrong", 400}, {"secret", event.EventID, 204}, {"secret", event.EventID, 204}} {
		body, _ := json.Marshal(event)
		req := httptest.NewRequest("POST", "/api/internal/commerce/subscription-state", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", tc.key)
		out := httptest.NewRecorder()
		server.Routes().ServeHTTP(out, req)
		if out.Code != tc.want {
			t.Fatal(out.Code, out.Body.String())
		}
	}
	if len(store.transactionalEmails) != 1 {
		t.Fatal("duplicate confirmation", len(store.transactionalEmails))
	}
}
