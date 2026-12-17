package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"mime"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type BillingLifecycleEvent struct {
	SchemaVersion int       `json:"schema_version"`
	EventID       string    `json:"event_id"`
	EventKind     string    `json:"event_kind"`
	CheckoutID    string    `json:"checkout_id"`
	Revision      int64     `json:"revision"`
	PersonID      string    `json:"person_id"`
	BuyerEmail    string    `json:"buyer_email"`
	ProductCode   string    `json:"product_code"`
	ObservedAt    time.Time `json:"observed_at"`
	Subscription  struct {
		State                  string `json:"state"`
		ProviderStatus         string `json:"providerStatus"`
		CancellationReason     string `json:"cancellationReason"`
		CancelAtPeriodEnd      bool   `json:"cancelAtPeriodEnd"`
		CollectionPaused       bool   `json:"collectionPaused"`
		CancelAt               int64  `json:"cancelAt"`
		PeriodStart, PeriodEnd int64
		LatestInvoice          string `json:"latestInvoice"`
	} `json:"subscription"`
}

var lifecycleUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (event BillingLifecycleEvent) validate() error {
	if event.SchemaVersion != 1 || event.EventKind != "subscription_state" || !lifecycleUUID.MatchString(event.CheckoutID) || !lifecycleUUID.MatchString(event.PersonID) || event.Revision < 1 || event.ObservedAt.IsZero() || event.EventID != fmt.Sprintf("subscription:%s:%d", event.CheckoutID, event.Revision) {
		return errors.New("invalid lifecycle identity")
	}
	if event.ProductCode != "insider.membership.monthly" && event.ProductCode != "insider.membership.annual" {
		return errors.New("invalid lifecycle product")
	}
	address, err := mail.ParseAddress(event.BuyerEmail)
	if err != nil || address.Address != event.BuyerEmail {
		return errors.New("invalid lifecycle recipient")
	}
	switch event.Subscription.State {
	case "active", "cancelling", "cancelled", "paused", "renewal_unpaid", "initial_unpaid", "expired", "disputed":
	default:
		return errors.New("invalid lifecycle state")
	}
	if event.Subscription.PeriodStart < 0 || event.Subscription.PeriodEnd < 0 || event.Subscription.PeriodEnd > 253402300799 || (event.Subscription.PeriodEnd != 0 && event.Subscription.PeriodEnd <= event.Subscription.PeriodStart) {
		return errors.New("invalid lifecycle period")
	}
	if event.cancellation() && event.Subscription.PeriodEnd <= 0 {
		return errors.New("invalid cancellation period")
	}
	return nil
}

func lifecycleMail(event BillingLifecycleEvent, previous *BillingLifecycleEvent, baseURL string) *TransactionalEmailJob {
	if !event.cancellation() || (previous != nil && previous.cancellation()) {
		return nil
	}
	end := time.Unix(event.Subscription.PeriodEnd, 0).UTC().Format("January 2, 2006 at 15:04 UTC")
	message := transactionalEmailRequest{SchemaVersion: 1, Kind: "insider.subscription_cancellation", PersonID: event.PersonID, IdempotencyKey: event.EventID + ":cancellation", Subject: "Your Insider renewal is cancelled"}
	message.Recipient.Email = event.BuyerEmail
	accountURL := strings.TrimRight(baseURL, "/") + "/account"
	message.Text = "Your bitcoin++ Insider subscription will not renew. The current billing period ends on " + end + ". Cancelling renewal does not remove access you have already paid for.\n\nManage your membership: " + accountURL
	message.HTML = emailBrandHeader(baseURL) + "<p>" + html.EscapeString("Your bitcoin++ Insider subscription will not renew. The current billing period ends on "+end+". Cancelling renewal does not remove access you have already paid for.") + "</p><p><a href=\"" + html.EscapeString(accountURL) + "\">Manage your membership</a></p>"
	return &TransactionalEmailJob{Message: message}
}

func (event BillingLifecycleEvent) cancellation() bool {
	return event.Subscription.State == "cancelling" || event.Subscription.State == "cancelled" || event.Subscription.CancelAtPeriodEnd
}

func sameLifecycle(a, b BillingLifecycleEvent) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return string(left) == string(right)
}
func nextLifecycle(event BillingLifecycleEvent, previous *BillingLifecycleEvent) error {
	if previous == nil {
		if event.Revision != 1 {
			return ErrOpenAccessConflict
		}
		return nil
	}
	if event.Revision != previous.Revision+1 || event.PersonID != previous.PersonID || event.ProductCode != previous.ProductCode || event.BuyerEmail != previous.BuyerEmail {
		return ErrOpenAccessConflict
	}
	return nil
}

func (store *MemoryStore) AcceptBillingLifecycle(_ context.Context, event BillingLifecycleEvent, baseURL string) error {
	if err := event.validate(); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, deleted := store.accountDeletions[event.PersonID]; deleted {
		return nil
	}
	if store.billingLifecycle == nil {
		store.billingLifecycle = make(map[string]map[int64]BillingLifecycleEvent)
	}
	events := store.billingLifecycle[event.CheckoutID]
	if existing, ok := events[event.Revision]; ok {
		if !sameLifecycle(existing, event) {
			return ErrOpenAccessConflict
		}
		return nil
	}
	var previous *BillingLifecycleEvent
	for _, old := range events {
		if previous == nil || old.Revision > previous.Revision {
			copy := old
			previous = &copy
		}
	}
	if err := nextLifecycle(event, previous); err != nil {
		return err
	}
	if job := lifecycleMail(event, previous, baseURL); job != nil {
		if err := job.Validate(); err != nil {
			return err
		}
		if existing := store.transactionalEmails[job.Message.IdempotencyKey]; existing != nil {
			if !sameTransactionalEmail(existing, job) {
				return ErrOpenAccessConflict
			}
		} else {
			now := time.Now().UTC()
			job.ID, job.State, job.AvailableAt, job.CreatedAt, job.UpdatedAt = randomUUID(), transactionalEmailPending, now, now, now
			store.transactionalEmails[job.Message.IdempotencyKey] = job
		}
	}
	if events == nil {
		events = make(map[int64]BillingLifecycleEvent)
		store.billingLifecycle[event.CheckoutID] = events
	}
	events[event.Revision] = event
	return nil
}

func (store *PostgresStore) AcceptBillingLifecycle(ctx context.Context, event BillingLifecycleEvent, baseURL string) error {
	if err := event.validate(); err != nil {
		return err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Match account deletion's lock order before the email outbox is touched.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:' || $1,0))`, event.PersonID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "insider-lifecycle:"+event.CheckoutID); err != nil {
		return err
	}
	var deleted bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, event.PersonID).Scan(&deleted); err != nil {
		return err
	}
	if deleted {
		return tx.Commit(ctx)
	}
	var raw []byte
	err = tx.QueryRow(ctx, `SELECT payload FROM insider_billing_lifecycle WHERE checkout_id=$1 AND revision=$2`, event.CheckoutID, event.Revision).Scan(&raw)
	if err == nil {
		var existing BillingLifecycleEvent
		if err = json.Unmarshal(raw, &existing); err != nil {
			return err
		}
		if !sameLifecycle(existing, event) {
			return ErrOpenAccessConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var previous *BillingLifecycleEvent
	err = tx.QueryRow(ctx, `SELECT payload FROM insider_billing_lifecycle WHERE checkout_id=$1 ORDER BY revision DESC LIMIT 1`, event.CheckoutID).Scan(&raw)
	if err == nil {
		previous = new(BillingLifecycleEvent)
		if err = json.Unmarshal(raw, previous); err != nil {
			return err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err = nextLifecycle(event, previous); err != nil {
		return err
	}
	if job := lifecycleMail(event, previous, baseURL); job != nil {
		if err = job.Validate(); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO insider_transactional_email_outbox(idempotency_key,kind,recipient_email,subject,text_body,html_body,person_id,state,available_at) VALUES($1,$2,$3,$4,$5,$6,$7,'pending',now()) ON CONFLICT(idempotency_key) DO NOTHING`, job.Message.IdempotencyKey, job.Message.Kind, job.Message.Recipient.Email, job.Message.Subject, job.Message.Text, job.Message.HTML, job.Message.PersonID)
		if err != nil {
			return err
		}
		saved, err := scanTransactionalEmail(tx.QueryRow(ctx, transactionalEmailSelect+` WHERE idempotency_key=$1`, job.Message.IdempotencyKey))
		if err != nil {
			return err
		}
		if !sameTransactionalEmail(saved, job) {
			return ErrOpenAccessConflict
		}
	}
	raw, err = json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO insider_billing_lifecycle(checkout_id,revision,event_id,payload) VALUES($1,$2,$3,$4)`, event.CheckoutID, event.Revision, event.EventID, raw); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (server *Server) billingLifecycle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !constantTimeBearer(r.Header.Get("Authorization"), server.config.CommerceFulfillmentToken) {
		http.Error(w, "Unauthorized", 401)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "JSON required", 415)
		return
	}
	var event BillingLifecycleEvent
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&event); err != nil || ensureJSONEnd(decoder) != nil || event.validate() != nil || r.Header.Get("Idempotency-Key") != event.EventID {
		http.Error(w, "Invalid lifecycle event", 400)
		return
	}
	if err := server.store.AcceptBillingLifecycle(r.Context(), event, server.config.BaseURL); err != nil {
		if errors.Is(err, ErrOpenAccessConflict) {
			http.Error(w, "Lifecycle revision conflict", 409)
		} else {
			http.Error(w, "Lifecycle temporarily unavailable", 503)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}
}
