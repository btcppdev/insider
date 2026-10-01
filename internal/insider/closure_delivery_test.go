package insider

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestClosureCancelsAcceptedCampaignAndPreservesReceiptDelivery(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				url := os.Getenv("INSIDER_TEST_DATABASE_URL")
				if url == "" {
					t.Skip("INSIDER_TEST_DATABASE_URL is not set")
				}
				pg, err := OpenPostgres(ctx, url)
				if err != nil {
					t.Fatal(err)
				}
				defer pg.Close()
				if err = pg.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err = pg.pool.Exec(ctx, `TRUNCATE insider_service_closure`); err != nil {
					t.Fatal(err)
				}
				defer pg.pool.Exec(ctx, `TRUNCATE insider_service_closure`)
				store = pg
			}
			publication := testPublication()
			publication.ID = ""
			publication.Slug = "closure-" + randomID()
			if err := store.Save(ctx, publication); err != nil {
				t.Fatal(err)
			}
			subscriber, err := store.GetOrCreateSubscriber(ctx, "closure-"+randomID()+"@example.test", "")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Truncate(time.Second)
			prefs := append([]SubscriptionPreference(nil), subscriber.Preferences...)
			for i := range prefs {
				if prefs[i].Stream == SeriesDeepDives.NewsletterStream() {
					prefs[i].Status = SubscriptionSubscribed
					prefs[i].DeliveryMode = DeliveryAsPublished
				}
			}
			if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, prefs, nil, "closure-test", now); err != nil {
				t.Fatal(err)
			}
			delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
			if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: now, Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}}); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveServiceClosure(ctx, ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &now}, now); err != nil {
				t.Fatal(err)
			}
			key := campaignJobKey(delivery.ID, subscriber.ID)
			if allowed, err := store.MailerJobAllowed(ctx, key); err != nil || allowed {
				t.Fatal("campaign allowed before reconciliation", allowed, err)
			}
			if allowed, err := store.MailerJobAllowed(ctx, "insider:receipt:fixture"); err != nil || !allowed {
				t.Fatal("receipt blocked", allowed, err)
			}
			if err := store.ReconcileClosureDeliveries(ctx, now.Add(-time.Second)); err != nil {
				t.Fatal(err)
			}
			jobs, err := store.PendingMailerSuppressions(ctx, now.Add(time.Hour), 1000)
			if err != nil {
				t.Fatal(err)
			}
			for _, job := range jobs {
				if job.JobKey == key {
					t.Fatal("early suppression")
				}
			}
			for i := 0; i < 2; i++ {
				if err := store.ReconcileClosureDeliveries(ctx, now); err != nil {
					t.Fatal(err)
				}
			}
			jobs, err = store.PendingMailerSuppressions(ctx, now.Add(time.Hour), 1000)
			if err != nil {
				t.Fatal(err)
			}
			found := 0
			for _, job := range jobs {
				if job.JobKey == key {
					found++
				}
			}
			if found != 1 {
				t.Fatal("missing or duplicated cancellation", found)
			}
			deliveries, err := store.Deliveries(ctx, publication.ID)
			if err != nil || len(deliveries) != 1 || deliveries[0].Status != DeliveryCanceled {
				t.Fatal(deliveries, err)
			}
			claimed, err := store.ClaimDeliveries(ctx, "closure-test", now, time.Minute, 10)
			if err != nil || len(claimed) != 0 {
				t.Fatal("claimed closed work", claimed, err)
			}
			// Closure must not publish new web/RSS work or consume confirmations.
			scheduled := testPublication()
			scheduled.ID = ""
			scheduled.Slug = "closed-scheduled-" + randomID()
			scheduled.Status = StatusScheduled
			scheduled.PublishAt = &now
			scheduled.PublishedAt = nil
			if err := store.Save(ctx, scheduled); err != nil {
				t.Fatal(err)
			}
			if due, err := store.PublishDue(ctx, now, 100); err != nil || len(due) != 0 {
				t.Fatal("published after closure", due, err)
			}
			if err := store.PublishNow(ctx, scheduled); !errors.Is(err, ErrServiceClosed) {
				t.Fatal("manual publish after closure", err)
			}
			saved, err := store.GetByID(ctx, scheduled.ID)
			if err != nil || saved.Status != StatusScheduled {
				t.Fatal("changed scheduled article", saved, err)
			}
			_, token, err := NewSubscriberToken(subscriber.ID, SubscriberTokenConfirmation, SeriesDeepDives.NewsletterStream(), "closure-test", now, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.SaveSubscriberToken(ctx, token); err != nil {
				t.Fatal(err)
			}
			if _, err := store.ConfirmSubscription(ctx, token.TokenHash, now); !errors.Is(err, ErrServiceClosed) {
				t.Fatal("confirmed after closure", err)
			}
			for i := range prefs {
				prefs[i].Status = SubscriptionSubscribed
			}
			if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, prefs, nil, "closed-preferences", now); !errors.Is(err, ErrServiceClosed) {
				t.Fatal("activated via preferences", err)
			}
			for i := range prefs {
				prefs[i].Status = SubscriptionUnsubscribed
			}
			if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, prefs, nil, "closed-unsubscribe", now); err != nil {
				t.Fatal("unsubscribe blocked", err)
			}
		})
	}
}
