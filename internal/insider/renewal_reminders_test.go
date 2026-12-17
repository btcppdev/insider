package insider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func testRenewalReminderSchedule(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	event := lifecycleFixture()
	event.Subscription.PeriodStart = now.Add(-24 * time.Hour).Unix()
	event.Subscription.PeriodEnd = now.Add(renewalReminderLead).Unix()
	save := func() {
		t.Helper()
		event.EventID = fmt.Sprintf("subscription:%s:%d", event.CheckoutID, event.Revision)
		if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
			t.Fatal(err)
		}
	}
	due := func(at time.Time, want int) {
		t.Helper()
		events, err := store.DueRenewalReminders(ctx, at, 100)
		if err != nil || len(events) != want {
			t.Fatalf("due reminders at %v = %d, %v; want %d", at, len(events), err, want)
		}
		if want == 1 && (events[0].CheckoutID != event.CheckoutID || events[0].Revision != event.Revision) {
			t.Fatal("scheduled an obsolete revision")
		}
	}
	save()
	due(now.Add(-time.Second), 0)
	due(now, 1)
	due(now.Add(13*24*time.Hour), 1) // Catch up after downtime, before the charge.
	due(now.Add(renewalReminderLead), 0)

	job := &TransactionalEmailJob{Message: renewalReminderMail(event, "https://beta.btcpp.dev")}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			copy := *job
			if _, err := store.EnqueueTransactionalEmail(ctx, &copy); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	due(now, 0)
	event.Revision++
	save()
	due(now, 0) // An unrelated new webhook revision is not another renewal.

	jobs, err := store.ClaimTransactionalEmails(ctx, "renewal-test", now.Add(time.Minute), time.Minute, 10)
	if err != nil || len(jobs) != 1 || jobs[0].Message.Kind != renewalReminderKind {
		t.Fatalf("one durable reminder = %d, %v", len(jobs), err)
	}
	jobs[0].State = transactionalEmailCancelled
	if err := store.UpdateTransactionalEmail(ctx, jobs[0]); err != nil {
		t.Fatal(err)
	}
	if jobs, err := store.ClaimTransactionalEmails(ctx, "another-worker", now.Add(time.Hour), time.Minute, 10); err != nil || len(jobs) != 0 {
		t.Fatalf("obsolete reminder reclaimed: %d, %v", len(jobs), err)
	}

	event.Revision++
	event.Subscription.PeriodEnd = now.Add(20 * 24 * time.Hour).Unix()
	save()
	due(now, 0)
	due(now.Add(6*24*time.Hour), 1) // New date replaces the old schedule.
	if err := store.BeginAccountDeletion(ctx, event.PersonID, "account-deleted:"+event.PersonID, now); err != nil {
		t.Fatal(err)
	}
	due(now.Add(6*24*time.Hour), 0)
}

func TestRenewalReminderScheduleMemory(t *testing.T) {
	testRenewalReminderSchedule(t, NewMemoryStore())
}

func TestRenewalReminderSchedulePostgres(t *testing.T) {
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
	testRenewalReminderSchedule(t, store)
	testRenewalReminderExcludedSubscriptions(t, store)
}

func testRenewalReminderExcludedSubscriptions(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	for _, state := range []string{"cancelling", "cancelled", "paused", "renewal_unpaid", "initial_unpaid", "expired", "disputed", "cancel_at", "paused_collection", "cancel_at_end"} {
		event := lifecycleFixture()
		event.Subscription.PeriodEnd = now.Add(24 * time.Hour).Unix()
		switch state {
		case "cancel_at":
			event.Subscription.CancelAt = event.Subscription.PeriodEnd
		case "paused_collection":
			event.Subscription.CollectionPaused = true
		case "cancel_at_end":
			event.Subscription.CancelAtPeriodEnd = true
		default:
			event.Subscription.State = state
		}
		if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
			t.Fatal(state, err)
		}
	}
	if events, err := store.DueRenewalReminders(ctx, now, 100); err != nil || len(events) != 0 {
		t.Fatalf("ineligible subscriptions scheduled: %d, %v", len(events), err)
	}
}

func TestRenewalReminderExcludedSubscriptions(t *testing.T) {
	testRenewalReminderExcludedSubscriptions(t, NewMemoryStore())
}

func TestRenewalReminderWorkerChecksCurrentBilling(t *testing.T) {
	for _, scenario := range []string{"monthly", "annual", "cancelled", "paused", "cancel_at", "cancel_at_end", "collection_paused", "changed_date", "missing", "billing_unavailable", "invalid_status", "mailer_retry", "retry_cancelled", "retry_changed_date", "deleted", "expired"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			store := NewMemoryStore()
			event := lifecycleFixture()
			event.Subscription.PeriodEnd = time.Now().Add(renewalReminderLead - time.Minute).Unix()
			if scenario == "annual" {
				event.ProductCode = openAccessAnnualProduct
			}
			if err := store.AcceptBillingLifecycle(ctx, event, "https://beta.btcpp.dev"); err != nil {
				t.Fatal(err)
			}
			current := event
			billingCode := http.StatusOK
			switch scenario {
			case "cancelled", "paused":
				current.Subscription.State = scenario
			case "cancel_at":
				current.Subscription.CancelAt = current.Subscription.PeriodEnd
			case "cancel_at_end":
				current.Subscription.CancelAtPeriodEnd = true
			case "collection_paused":
				current.Subscription.CollectionPaused = true
			case "changed_date":
				current.Subscription.PeriodEnd += int64(30 * 24 * time.Hour / time.Second)
			case "missing":
				billingCode = http.StatusNotFound
			case "billing_unavailable":
				billingCode = http.StatusServiceUnavailable
			case "invalid_status":
				current.CheckoutID = randomUUID()
			}
			var mailed []directMailerJob
			statusCalls := 0
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/billing/status":
					statusCalls++
					var request billingRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.PersonID != event.PersonID || request.CheckoutID != event.CheckoutID || request.ProductCode != event.ProductCode || r.Header.Get("Authorization") != "Bearer test-billing-token" {
						t.Error("unverified billing request", err)
					}
					w.WriteHeader(billingCode)
					_ = json.NewEncoder(w).Encode(current)
				case "/job":
					var message directMailerJob
					if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
						t.Error(err)
					}
					mailed = append(mailed, message)
					if (scenario == "mailer_retry" || strings.HasPrefix(scenario, "retry_")) && len(mailed) == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					_, _ = w.Write([]byte(`{"success":true,"code":200}`))
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer backend.Close()
			server := NewServer(ServerConfig{BaseURL: "https://beta.btcpp.dev", CommerceManagementEndpoint: backend.URL + "/billing", CommerceToken: "test-billing-token",
				MailerEndpoint: backend.URL, MailerSecret: "test-mail-secret", MailerFrom: "Insider <insider@example.test>", MailerDomain: "example.test"}, store, log.New(io.Discard, "", 0))
			server.enqueueDueRenewalReminders(ctx, time.Now(), 100)
			key := renewalReminderKey(event)
			if store.transactionalEmails[key] == nil {
				t.Fatal("reminder was not queued")
			}
			if scenario == "expired" {
				// A reminder can expire during a mailer outage. It must never
				// announce an upcoming charge once that date has passed.
				expired := event
				expired.Subscription.PeriodEnd = time.Now().Add(-time.Minute).Unix()
				expiredKey := renewalReminderKey(expired)
				job := store.transactionalEmails[key]
				delete(store.transactionalEmails, key)
				job.Message.IdempotencyKey = expiredKey
				store.transactionalEmails[expiredKey] = job
				key = expiredKey
				event = expired
				// Keep the scheduler from materializing the old lifecycle date.
				store.billingLifecycle = nil
			}
			if scenario == "deleted" {
				if err := store.BeginAccountDeletion(ctx, event.PersonID, "account-deleted:"+event.PersonID, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			server.processTransactionalEmails(ctx, 10)
			wantState, wantSent := transactionalEmailCancelled, 0
			switch scenario {
			case "monthly", "annual":
				wantState, wantSent = transactionalEmailSent, 1
			case "billing_unavailable", "invalid_status":
				wantState = transactionalEmailPending
			case "mailer_retry", "retry_cancelled", "retry_changed_date":
				wantState, wantSent = transactionalEmailPending, 1
			case "deleted":
				wantState = transactionalEmailErased
			}
			job := store.transactionalEmails[key]
			if job.State != wantState || len(mailed) != wantSent {
				t.Fatalf("state=%s, attempts to mail=%d; want %s, %d; error=%s", job.State, len(mailed), wantState, wantSent, job.LastError)
			}
			if scenario == "deleted" && statusCalls != 0 {
				t.Fatal("deleted account reached billing")
			}
			if wantState == transactionalEmailPending {
				if !job.AvailableAt.After(time.Now()) {
					t.Fatal("failed attempt did not back off")
				}
				billingCode = http.StatusOK
				current = event
				wantRetryState := transactionalEmailSent
				if scenario == "retry_cancelled" {
					current.Subscription.State = "cancelled"
					wantRetryState = transactionalEmailCancelled
				} else if scenario == "retry_changed_date" {
					current.Subscription.PeriodEnd += 3600
					wantRetryState = transactionalEmailCancelled
				}
				job.AvailableAt = time.Now().Add(-time.Second)
				server.processTransactionalEmails(ctx, 10)
				if store.transactionalEmails[key].State != wantRetryState || statusCalls != 2 {
					t.Fatal("retry did not recheck current billing")
				}
				if wantRetryState == transactionalEmailCancelled && len(mailed) != 1 {
					t.Fatal("obsolete reminder retried at mailer")
				}
			}
			count := len(mailed)
			server.processTransactionalEmails(ctx, 10)
			if len(mailed) != count {
				t.Fatal("worker sent duplicate renewal reminder")
			}
			for _, mail := range mailed {
				if mail.JobKey != "insider:"+key || mail.To != event.BuyerEmail || !strings.Contains(mail.HTML, "/static/insider-email-logo.png") || !strings.Contains(mail.HTML, "https://beta.btcpp.dev/account") || !strings.Contains(mail.Text, time.Unix(event.Subscription.PeriodEnd, 0).UTC().Format("January 2, 2006")) {
					t.Fatal("incorrect renewal message or identity")
				}
			}
		})
	}
}
