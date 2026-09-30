package insider

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func (store *MemoryStore) CompleteAccountDeletion(_ context.Context, personID, eventID string, now time.Time) (bool, error) {
	if !validAccountDeletionIdentity(personID, eventID) || now.IsZero() {
		return false, errors.New("invalid deletion completion")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	job := store.accountDeletionJobs[personID]
	if job == nil || job.EventID != eventID {
		return false, ErrNotFound
	}
	if !job.LocalCleaned {
		return false, nil
	}
	linked := func(subscriberID string) bool {
		subscriber := store.subscribers[subscriberID]
		return subscriber != nil && subscriber.PersonID == personID
	}
	erased := func(key string) bool {
		marker := store.mailerErasures[key]
		return marker != nil && marker.AcknowledgedAt != nil
	}
	for _, email := range store.transactionalEmails {
		if (email.Message.PersonID == personID || linked(email.Message.SubscriberID)) && !erased("insider:"+email.Message.IdempotencyKey) {
			return false, nil
		}
	}
	for _, audience := range store.campaignAudiences {
		for _, recipient := range audience.Recipients {
			if linked(recipient.SubscriberID) && !erased(campaignJobKey(audience.DeliveryID, recipient.SubscriberID)) {
				return false, nil
			}
		}
	}
	if job.CompletedAt == nil {
		stamp := now.UTC()
		job.CompletedAt = &stamp
	}
	return true, nil
}

func (store *PostgresStore) CompleteAccountDeletion(ctx context.Context, personID, eventID string, now time.Time) (bool, error) {
	if !validAccountDeletionIdentity(personID, eventID) || now.IsZero() {
		return false, errors.New("invalid deletion completion")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, personID); err != nil {
		return false, err
	}
	var cleaned *time.Time
	if err = tx.QueryRow(ctx, `SELECT local_cleaned_at FROM insider_account_deletions WHERE person_id=$1 AND event_id=$2 FOR UPDATE`, personID, eventID).Scan(&cleaned); errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	} else if err != nil {
		return false, err
	}
	if cleaned == nil {
		return false, nil
	}
	// Derive obligations from durable ownership, not just existing erasure rows:
	// a missing marker must block completion just like an unacknowledged marker.
	var outstanding bool
	err = tx.QueryRow(ctx, `WITH required(job_key) AS (
 SELECT 'insider:'||idempotency_key FROM insider_transactional_email_outbox
 WHERE person_id=$1 OR subscriber_id IN (SELECT id::text FROM insider_subscribers WHERE person_id=$1)
 UNION
 SELECT 'insider:campaign:'||r.delivery_id::text||':'||r.subscriber_id::text
 FROM insider_campaign_audience_recipients r JOIN insider_subscribers s ON s.id=r.subscriber_id WHERE s.person_id=$1
 ) SELECT EXISTS(SELECT 1 FROM required r LEFT JOIN insider_mailer_erasures e ON e.job_key=r.job_key WHERE e.acknowledged_at IS NULL)`, personID).Scan(&outstanding)
	if err != nil || outstanding {
		return false, err
	}
	if _, err = tx.Exec(ctx, `UPDATE insider_account_deletions SET completed_at=COALESCE(completed_at,$3) WHERE person_id=$1 AND event_id=$2`, personID, eventID, now.UTC()); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
