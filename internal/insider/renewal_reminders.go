package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const renewalReminderKind = "insider.subscription_renewal_reminder"
const renewalReminderLead = 14 * 24 * time.Hour

var errRenewalReminderObsolete = errors.New("renewal reminder no longer applies")

// The identity belongs to a billing period, not a webhook revision. Replayed
// events and worker restarts must not send a second notice for the same renewal.
func renewalReminderKey(event BillingLifecycleEvent) string {
	return fmt.Sprintf("subscription-renewal:%s:%s:%d", event.CheckoutID,
		strings.TrimPrefix(event.ProductCode, "insider.membership."), event.Subscription.PeriodEnd)
}

func renewalReminderDue(event BillingLifecycleEvent, now time.Time) bool {
	return event.Subscription.State == "active" && !event.Subscription.CancelAtPeriodEnd &&
		!event.Subscription.CollectionPaused && event.Subscription.CancelAt == 0 &&
		event.Subscription.PeriodEnd > now.Unix() && event.Subscription.PeriodEnd <= now.Add(renewalReminderLead).Unix()
}

func (store *MemoryStore) DueRenewalReminders(_ context.Context, now time.Time, maximum int) ([]BillingLifecycleEvent, error) {
	if now.IsZero() || maximum <= 0 {
		return nil, errors.New("valid renewal reminder query is required")
	}
	store.mu.RLock()
	defer store.mu.RUnlock()
	events := make([]BillingLifecycleEvent, 0)
	for _, revisions := range store.billingLifecycle {
		var latest BillingLifecycleEvent
		for _, event := range revisions {
			if event.Revision > latest.Revision {
				latest = event
			}
		}
		if _, deleted := store.accountDeletions[latest.PersonID]; deleted {
			continue
		}
		if latest.BuyerEmail != "" && renewalReminderDue(latest, now) && store.transactionalEmails[renewalReminderKey(latest)] == nil {
			events = append(events, latest)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		if events[i].Subscription.PeriodEnd == events[j].Subscription.PeriodEnd {
			return events[i].CheckoutID < events[j].CheckoutID
		}
		return events[i].Subscription.PeriodEnd < events[j].Subscription.PeriodEnd
	})
	if len(events) > maximum {
		events = events[:maximum]
	}
	return events, nil
}

func (store *PostgresStore) DueRenewalReminders(ctx context.Context, now time.Time, maximum int) ([]BillingLifecycleEvent, error) {
	if now.IsZero() || maximum <= 0 {
		return nil, errors.New("valid renewal reminder query is required")
	}
	rows, err := store.pool.Query(ctx, `WITH latest AS (
		SELECT DISTINCT ON (checkout_id) checkout_id,payload FROM insider_billing_lifecycle ORDER BY checkout_id,revision DESC
	) SELECT payload FROM latest
	WHERE payload->>'buyer_email'<>'' AND payload->'subscription'->>'state'='active'
		AND NOT (payload->'subscription'->>'cancelAtPeriodEnd')::boolean
		AND NOT (payload->'subscription'->>'collectionPaused')::boolean
		AND (payload->'subscription'->>'cancelAt')::bigint=0
		AND (payload->'subscription'->>'PeriodEnd')::bigint>$1
		AND (payload->'subscription'->>'PeriodEnd')::bigint<=$2
		AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=payload->>'person_id')
		AND NOT EXISTS(SELECT 1 FROM insider_transactional_email_outbox j WHERE j.idempotency_key=
			'subscription-renewal:'||checkout_id::text||':'||replace(payload->>'product_code','insider.membership.','')||':'||(payload->'subscription'->>'PeriodEnd'))
	ORDER BY (payload->'subscription'->>'PeriodEnd')::bigint,checkout_id LIMIT $3`, now.Unix(), now.Add(renewalReminderLead).Unix(), maximum)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]BillingLifecycleEvent, 0)
	for rows.Next() {
		var payload []byte
		var event BillingLifecycleEvent
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(payload, &event); err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func renewalReminderMail(event BillingLifecycleEvent, baseURL string) transactionalEmailRequest {
	term := "monthly"
	if event.ProductCode == openAccessAnnualProduct {
		term = "annual"
	}
	date := time.Unix(event.Subscription.PeriodEnd, 0).UTC().Format("January 2, 2006")
	accountURL := strings.TrimRight(baseURL, "/") + "/account"
	intro := "Your " + term + " bitcoin++ Insider membership is scheduled to renew automatically on " + date + " (UTC)."
	message := transactionalEmailRequest{SchemaVersion: 1, Kind: renewalReminderKind, PersonID: event.PersonID,
		IdempotencyKey: renewalReminderKey(event), Subject: "Your Insider membership renews on " + date}
	message.Recipient.Email = event.BuyerEmail
	message.Text = intro + "\n\nYou don’t need to do anything to keep reading. To cancel your renewal, visit your account before that date.\n\nManage membership: " + accountURL
	message.HTML = `<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width,initial-scale=1"></head><body style="margin:0;background:#080808;color:#eee9de;font-family:Arial,sans-serif;font-size:16px;line-height:1.6"><div style="max-width:580px;margin:0 auto;padding:24px">` +
		emailBrandHeader(baseURL) + `<h1 style="font-size:28px;line-height:1.2;margin:0 0 24px">Keep reading with Insider.</h1><p>` + html.EscapeString(intro) +
		`</p><p>You don’t need to do anything to keep reading. To cancel your renewal, visit your account before that date.</p><p style="margin:28px 0"><a style="display:inline-block;background:#eee9de;color:#111;padding:12px 20px;text-decoration:none;font-weight:bold;border-radius:4px" href="` + html.EscapeString(accountURL) + `">Manage membership</a></p></div></body></html>`
	return message
}

// Lifecycle events are the durable schedule. Materialize mail only when due,
// including after downtime, so a cancelled or changed period has no stale timer.
func (server *Server) enqueueDueRenewalReminders(ctx context.Context, now time.Time, maximum int) {
	if server.config.CommerceManagementEndpoint == "" || server.config.CommerceToken == "" {
		return
	}
	events, err := server.store.DueRenewalReminders(ctx, now, maximum)
	if err != nil {
		server.logger.Printf("find renewal reminders: %v", err)
		return
	}
	for _, event := range events {
		job := &TransactionalEmailJob{Message: renewalReminderMail(event, server.config.BaseURL)}
		if _, err := server.store.EnqueueTransactionalEmail(ctx, job); err != nil && !errors.Is(err, ErrAccountDeleted) {
			server.logger.Printf("enqueue renewal reminder %s: %v", event.CheckoutID, err)
		}
	}
}

// Status refreshes Stripe through shared commerce. Check immediately before
// queue handoff, including retries, rather than trusting an old lifecycle event.
func (server *Server) checkRenewalReminder(ctx context.Context, message transactionalEmailRequest, now time.Time) error {
	parts := strings.Split(message.IdempotencyKey, ":")
	if len(parts) != 4 || parts[0] != "subscription-renewal" || !lifecycleUUID.MatchString(parts[1]) || (parts[2] != "monthly" && parts[2] != "annual") || message.PersonID == "" {
		return errors.New("invalid renewal reminder identity")
	}
	end, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || end <= 0 {
		return errors.New("invalid renewal reminder date")
	}
	if end <= now.Unix() {
		return errRenewalReminderObsolete
	}
	if end > now.Add(renewalReminderLead).Unix() {
		return errors.New("renewal reminder is not due yet")
	}
	var status billingStatus
	product := "insider.membership." + parts[2]
	code, err := server.billingAPI(ctx, "status", billingRequest{PersonID: message.PersonID, CheckoutID: parts[1], ProductCode: product}, &status)
	if code == http.StatusNotFound {
		return errRenewalReminderObsolete
	}
	if err != nil {
		return err
	}
	if code != http.StatusOK || status.CheckoutID != parts[1] || status.ProductCode != product || status.Revision < 1 || status.Subscription.State == "" || status.Subscription.PeriodEnd <= 0 {
		return errors.New("renewal reminder billing status could not be verified")
	}
	if status.Subscription.State != "active" || status.Subscription.CancelAtPeriodEnd || status.Subscription.CollectionPaused || status.Subscription.CancelAt != 0 || status.Subscription.PeriodEnd != end {
		return errRenewalReminderObsolete
	}
	return nil
}
