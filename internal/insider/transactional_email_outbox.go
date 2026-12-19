package insider

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"time"
)

const (
	transactionalEmailPending    = "pending"
	transactionalEmailProcessing = "processing"
	transactionalEmailSent       = "sent"
	transactionalEmailErased     = "erased"
	transactionalEmailCancelled  = "cancelled"
)

type TransactionalEmailJob struct {
	ErasedAt    *time.Time
	ID          string
	Message     transactionalEmailRequest
	State       string
	Attempts    int
	AvailableAt time.Time
	LeaseUntil  *time.Time
	LeasedBy    string
	LastError   string
	AcceptedAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (job *TransactionalEmailJob) Validate() error {
	if job == nil || job.Message.SchemaVersion != 1 || !validTransactionalEmailKind(job.Message.Kind) || strings.TrimSpace(job.Message.IdempotencyKey) == "" ||
		len(job.Message.IdempotencyKey) > 200 || strings.TrimSpace(job.Message.Subject) == "" || len(job.Message.Subject) > 200 ||
		job.Message.Text == "" || len(job.Message.Text) > 1<<20 || job.Message.HTML == "" || len(job.Message.HTML) > 1<<20 {
		return errors.New("transactional email is invalid")
	}
	address, err := mail.ParseAddress(strings.TrimSpace(job.Message.Recipient.Email))
	if err != nil || address.Address != strings.TrimSpace(job.Message.Recipient.Email) {
		return errors.New("transactional email recipient is invalid")
	}
	job.Message.Recipient.Email = normalizeEmail(address.Address)
	if job.Message.Recipient.Email == "" {
		return errors.New("transactional email recipient is invalid")
	}
	return nil
}

func validTransactionalEmailKind(kind string) bool {
	switch kind {
	case "insider.subscription_confirmation", "insider.checkout_confirmation", "insider.editorial_test", "insider.receipt", "insider.receipt_adjustment", "insider.subscription_cancellation", renewalReminderKind:
		return true
	default:
		return false
	}
}

func sameTransactionalEmail(left, right *TransactionalEmailJob) bool {
	return left != nil && right != nil && left.Message.SchemaVersion == right.Message.SchemaVersion &&
		left.Message.SubscriberID == right.Message.SubscriberID && left.Message.PersonID == right.Message.PersonID && left.Message.Kind == right.Message.Kind && left.Message.IdempotencyKey == right.Message.IdempotencyKey &&
		left.Message.Recipient.Email == right.Message.Recipient.Email && left.Message.Subject == right.Message.Subject &&
		left.Message.Text == right.Message.Text && left.Message.HTML == right.Message.HTML
}

// Receipt facts are verified before enqueueing. A later template deployment may
// change their HTML without changing the receipt or its intended recipient.
// Keep the first queued message intact instead of failing a payment replay or
// creating another email. Worker updates still require an exact message match.
func sameTransactionalEmailReplay(saved, incoming *TransactionalEmailJob) bool {
	if saved != nil && incoming != nil && (saved.Message.Kind == "insider.receipt" || saved.Message.Kind == "insider.receipt_adjustment") {
		copy := *incoming
		copy.Message.HTML = saved.Message.HTML
		return sameTransactionalEmail(saved, &copy)
	}
	return sameTransactionalEmail(saved, incoming)
}

func cloneTransactionalEmail(job *TransactionalEmailJob) *TransactionalEmailJob {
	if job == nil {
		return nil
	}
	copy := *job
	return &copy
}

func (store *MemoryStore) EnqueueTransactionalEmail(_ context.Context, job *TransactionalEmailJob) (bool, error) {
	if err := job.Validate(); err != nil {
		return false, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, deleted := store.accountDeletions[job.Message.PersonID]; deleted {
		return false, ErrAccountDeleted
	}
	if job.Message.SubscriberID != "" {
		subscriber := store.subscribers[job.Message.SubscriberID]
		if subscriber != nil {
			if _, deleted := store.accountDeletions[subscriber.PersonID]; deleted {
				return false, ErrAccountDeleted
			}
		}
		if subscriber == nil || subscriber.Email != job.Message.Recipient.Email || (job.Message.PersonID != "" && subscriber.PersonID != job.Message.PersonID) {
			return false, errors.New("transactional subscriber ownership mismatch")
		}
	}
	if existing := store.transactionalEmails[job.Message.IdempotencyKey]; existing != nil {
		if !sameTransactionalEmailReplay(existing, job) {
			return false, ErrOpenAccessConflict
		}
		*job = *cloneTransactionalEmail(existing)
		return false, nil
	}
	now := time.Now().UTC()
	copy := cloneTransactionalEmail(job)
	copy.ID, copy.State, copy.AvailableAt, copy.CreatedAt, copy.UpdatedAt = randomUUID(), transactionalEmailPending, now, now, now
	store.transactionalEmails[copy.Message.IdempotencyKey] = copy
	*job = *cloneTransactionalEmail(copy)
	return true, nil
}

func (store *MemoryStore) ClaimTransactionalEmails(_ context.Context, worker string, now time.Time, lease time.Duration, maximum int) ([]*TransactionalEmailJob, error) {
	worker = strings.TrimSpace(worker)
	if worker == "" || now.IsZero() || lease <= 0 || maximum <= 0 {
		return nil, errors.New("valid transactional email claim is required")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	candidates := make([]*TransactionalEmailJob, 0)
	for _, job := range store.transactionalEmails {
		if store.mailerErasures["insider:"+job.Message.IdempotencyKey] != nil {
			continue
		}
		claimable := job.State == transactionalEmailPending || job.State == transactionalEmailProcessing && (job.LeaseUntil == nil || !job.LeaseUntil.After(now))
		if claimable && !job.AvailableAt.After(now) {
			candidates = append(candidates, job)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].CreatedAt.Before(candidates[j].CreatedAt)
	})
	if len(candidates) > maximum {
		candidates = candidates[:maximum]
	}
	claimed := make([]*TransactionalEmailJob, 0, len(candidates))
	for _, job := range candidates {
		until := now.Add(lease)
		job.State, job.Attempts, job.LeasedBy, job.LeaseUntil, job.UpdatedAt = transactionalEmailProcessing, job.Attempts+1, worker, &until, now
		claimed = append(claimed, cloneTransactionalEmail(job))
	}
	return claimed, nil
}

func (store *MemoryStore) UpdateTransactionalEmail(_ context.Context, update *TransactionalEmailJob) error {
	if update == nil || (update.State != transactionalEmailPending && update.State != transactionalEmailSent && update.State != transactionalEmailCancelled) || strings.TrimSpace(update.LeasedBy) == "" {
		return errors.New("valid transactional email update is required")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.transactionalEmails[update.Message.IdempotencyKey]
	if current == nil || current.ID != update.ID || current.State != transactionalEmailProcessing || current.LeasedBy != update.LeasedBy || !sameTransactionalEmail(current, update) {
		return ErrNotFound
	}
	copy := cloneTransactionalEmail(update)
	copy.LeaseUntil, copy.LeasedBy, copy.UpdatedAt = nil, "", time.Now().UTC()
	store.transactionalEmails[copy.Message.IdempotencyKey] = copy
	return nil
}

func (store *PostgresStore) EnqueueTransactionalEmail(ctx context.Context, job *TransactionalEmailJob) (bool, error) {
	if err := job.Validate(); err != nil {
		return false, err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if job.Message.PersonID != "" {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, job.Message.PersonID); err != nil {
			return false, err
		}
		var deleted bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, job.Message.PersonID).Scan(&deleted); err != nil {
			return false, err
		}
		if deleted {
			return false, ErrAccountDeleted
		}
	}
	if job.Message.SubscriberID != "" {
		var personID, email string
		if err = tx.QueryRow(ctx, `SELECT person_id,email::text FROM insider_subscribers WHERE id=$1::uuid FOR UPDATE`, job.Message.SubscriberID).Scan(&personID, &email); err != nil {
			return false, err
		}
		var deleted bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, personID).Scan(&deleted); err != nil {
			return false, err
		}
		if deleted {
			return false, ErrAccountDeleted
		}
		if normalizeEmail(email) != job.Message.Recipient.Email || (job.Message.PersonID != "" && job.Message.PersonID != personID) {
			return false, errors.New("transactional subscriber ownership mismatch")
		}
	}
	command, err := tx.Exec(ctx, `INSERT INTO insider_transactional_email_outbox(
		idempotency_key,kind,recipient_email,subject,text_body,html_body,state,available_at,person_id,subscriber_id
	) VALUES($1,$2,$3,$4,$5,$6,'pending',now(),$7,$8) ON CONFLICT(idempotency_key) DO NOTHING`,
		job.Message.IdempotencyKey, job.Message.Kind, job.Message.Recipient.Email, job.Message.Subject, job.Message.Text, job.Message.HTML, job.Message.PersonID, job.Message.SubscriberID)
	if err != nil {
		return false, err
	}
	created := command.RowsAffected() == 1
	loaded, err := scanTransactionalEmail(tx.QueryRow(ctx, transactionalEmailSelect+` WHERE idempotency_key=$1`, job.Message.IdempotencyKey))
	if err != nil {
		return false, err
	}
	if !sameTransactionalEmailReplay(loaded, job) {
		return false, ErrOpenAccessConflict
	}
	*job = *loaded
	return created, tx.Commit(ctx)
}

func (store *PostgresStore) ClaimTransactionalEmails(ctx context.Context, worker string, now time.Time, lease time.Duration, maximum int) ([]*TransactionalEmailJob, error) {
	worker = strings.TrimSpace(worker)
	if worker == "" || now.IsZero() || lease <= 0 || maximum <= 0 {
		return nil, errors.New("valid transactional email claim is required")
	}
	rows, err := store.pool.Query(ctx, `WITH candidates AS (
		SELECT id FROM insider_transactional_email_outbox
		WHERE NOT EXISTS(SELECT 1 FROM insider_mailer_erasures e WHERE e.job_key='insider:'||insider_transactional_email_outbox.idempotency_key) AND available_at <= $1 AND (state='pending' OR (state='processing' AND (lease_until IS NULL OR lease_until <= $1)))
		ORDER BY created_at,id FOR UPDATE SKIP LOCKED LIMIT $2
	), claimed AS (
		UPDATE insider_transactional_email_outbox job SET state='processing',attempts=attempts+1,
			lease_until=$3,leased_by=$4,updated_at=$1
		FROM candidates WHERE job.id=candidates.id
		RETURNING job.id::text,job.idempotency_key,job.kind,job.recipient_email::text,job.subject,
			job.text_body,job.html_body,job.state,job.attempts,job.available_at,job.lease_until,
			job.leased_by,job.last_error,job.accepted_at,job.created_at,job.updated_at,job.person_id,job.subscriber_id,job.erased_at
	) SELECT * FROM claimed ORDER BY created_at,id`, now.UTC(), maximum, now.UTC().Add(lease), worker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]*TransactionalEmailJob, 0)
	for rows.Next() {
		job, err := scanTransactionalEmail(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (store *PostgresStore) UpdateTransactionalEmail(ctx context.Context, update *TransactionalEmailJob) error {
	if update == nil || (update.State != transactionalEmailPending && update.State != transactionalEmailSent && update.State != transactionalEmailCancelled) || strings.TrimSpace(update.LeasedBy) == "" {
		return errors.New("valid transactional email update is required")
	}
	command, err := store.pool.Exec(ctx, `UPDATE insider_transactional_email_outbox SET
		state=$4,available_at=$5,lease_until=NULL,leased_by='',last_error=$6,accepted_at=$7,updated_at=now()
		WHERE id=$1::uuid AND idempotency_key=$2 AND state='processing' AND leased_by=$3`,
		update.ID, update.Message.IdempotencyKey, update.LeasedBy, update.State, update.AvailableAt,
		boundedError(update.LastError), update.AcceptedAt)
	if err != nil {
		return err
	}
	if command.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const transactionalEmailSelect = `SELECT id::text,idempotency_key,kind,recipient_email::text,subject,
	text_body,html_body,state,attempts,available_at,lease_until,leased_by,last_error,accepted_at,created_at,updated_at,person_id,subscriber_id,erased_at
	FROM insider_transactional_email_outbox`

func scanTransactionalEmail(row rowScanner) (*TransactionalEmailJob, error) {
	job := new(TransactionalEmailJob)
	job.Message.SchemaVersion = 1
	err := row.Scan(&job.ID, &job.Message.IdempotencyKey, &job.Message.Kind, &job.Message.Recipient.Email,
		&job.Message.Subject, &job.Message.Text, &job.Message.HTML, &job.State, &job.Attempts,
		&job.AvailableAt, &job.LeaseUntil, &job.LeasedBy, &job.LastError, &job.AcceptedAt, &job.CreatedAt, &job.UpdatedAt, &job.Message.PersonID, &job.Message.SubscriberID, &job.ErasedAt)
	return job, err
}

func (server *Server) enqueueTransactionalEmail(ctx context.Context, message transactionalEmailRequest) error {
	if strings.TrimSpace(server.config.MailerEndpoint) == "" {
		return fmt.Errorf("%w: transactional email endpoint", ErrDestinationNotConfigured)
	}
	job := &TransactionalEmailJob{Message: message}
	if _, err := server.store.EnqueueTransactionalEmail(ctx, job); err != nil {
		return err
	}
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}
	return nil
}

func (server *Server) processTransactionalEmails(ctx context.Context, maximum int) {
	if strings.TrimSpace(server.config.MailerEndpoint) == "" || maximum <= 0 {
		return
	}
	server.enqueueDueRenewalReminders(ctx, time.Now().UTC(), maximum)
	processed := 0
	for processed < maximum {
		// Renewal verification can make a provider call. Claim immediately before
		// sending so later messages cannot outlive their lease while waiting.
		limit := 1
		if remaining := maximum - processed; remaining < limit {
			limit = remaining
		}
		jobs, err := server.store.ClaimTransactionalEmails(ctx, server.workerID, time.Now().UTC(), 2*time.Minute, limit)
		if err != nil {
			server.logger.Printf("claim transactional emails: %v", err)
			return
		}
		if len(jobs) == 0 {
			return
		}
		for _, job := range jobs {
			err := server.sendTransactionalEmail(ctx, job.Message)
			now := time.Now().UTC()
			if err == nil {
				job.State, job.LastError, job.AcceptedAt = transactionalEmailSent, "", &now
			} else if errors.Is(err, errRenewalReminderObsolete) {
				job.State, job.LastError = transactionalEmailCancelled, "Renewal reminder no longer applies"
			} else {
				job.State, job.LastError, job.AvailableAt = transactionalEmailPending, err.Error(), now.Add(deliveryRetryDelay(job.Attempts))
			}
			if updateErr := server.store.UpdateTransactionalEmail(ctx, job); updateErr != nil && !errors.Is(updateErr, ErrNotFound) {
				server.logger.Printf("update transactional email %s: %v", job.ID, updateErr)
			}
			processed++
		}
	}
}

func (server *Server) sendTransactionalEmail(ctx context.Context, message transactionalEmailRequest) error {
	if message.PersonID != "" {
		deleted, err := server.store.AccountDeleted(ctx, message.PersonID)
		if err != nil {
			return err
		}
		if deleted {
			return ErrAccountDeleted
		}
	}
	if message.SubscriberID != "" {
		allowed, err := server.sessionUserAllowed(ctx, &User{SubscriberID: message.SubscriberID})
		if err != nil {
			return err
		}
		if !allowed {
			return ErrAccountDeleted
		}
	}
	allowed, err := server.store.MailerJobAllowed(ctx, "insider:"+message.IdempotencyKey)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrAccountDeleted
	}
	if message.Kind == renewalReminderKind {
		if err := server.checkRenewalReminder(ctx, message, time.Now().UTC()); err != nil {
			return err
		}
	}

	_, err = (DirectMailer{Endpoint: server.config.MailerEndpoint, Secret: server.config.MailerSecret,
		From: server.config.MailerFrom, Domain: server.config.MailerDomain, HTTP: server.httpClient}).Send(ctx,
		directMailerMessage{ID: message.IdempotencyKey, To: message.Recipient.Email, Subject: message.Subject, Text: message.Text, HTML: message.HTML})
	return err
}
