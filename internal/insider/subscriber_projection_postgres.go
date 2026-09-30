package insider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (store *PostgresStore) ClaimSubscriberProjections(ctx context.Context, worker string, now time.Time, lease time.Duration, maximum int) ([]*SubscriberProjection, error) {
	worker = strings.TrimSpace(worker)
	if worker == "" || lease <= 0 || maximum <= 0 {
		return nil, errors.New("valid projection claim is required")
	}
	now = now.UTC()
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `
		INSERT INTO insider_subscriber_projection_outbox(
		  subscriber_id,person_id,subscriber_tier,newsletter_status,version,state,available_at,as_of,updated_at
		)
		SELECT subscriber.id,subscriber.person_id,
		  CASE WHEN EXISTS(
		    SELECT 1 FROM insider_access_grants access_grant
		    WHERE access_grant.person_id=subscriber.person_id AND access_grant.benefit='membership'
		      AND access_grant.revoked_at IS NULL AND access_grant.starts_at <= $1
		      AND (access_grant.ends_at IS NULL OR access_grant.ends_at > $1)
		  ) THEN 'paid'
		  WHEN EXISTS(
		    SELECT 1 FROM insider_subscription_preferences preference
		    WHERE preference.subscriber_id=subscriber.id AND preference.status='subscribed'
		  ) THEN 'free' ELSE 'none' END,
		  CASE WHEN EXISTS(
		    SELECT 1 FROM insider_subscription_preferences preference
		    WHERE preference.subscriber_id=subscriber.id AND preference.status='subscribed'
		  ) THEN 'subscribed' ELSE 'not_subscribed' END,
		  1,'pending',$1,$1,$1
		FROM insider_subscribers subscriber
		WHERE subscriber.person_id <> '' AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=subscriber.person_id)
		ON CONFLICT(subscriber_id) DO UPDATE SET
		  person_id=excluded.person_id,
		  subscriber_tier=excluded.subscriber_tier,
		  newsletter_status=excluded.newsletter_status,
		  version=insider_subscriber_projection_outbox.version+1,
		  state='pending',available_at=$1,lease_until=NULL,leased_by='',last_error='',as_of=$1,updated_at=$1
		WHERE insider_subscriber_projection_outbox.person_id IS DISTINCT FROM excluded.person_id
		   OR insider_subscriber_projection_outbox.subscriber_tier IS DISTINCT FROM excluded.subscriber_tier
		   OR insider_subscriber_projection_outbox.newsletter_status IS DISTINCT FROM excluded.newsletter_status
	`, now)
	if err != nil {
		return nil, fmt.Errorf("reconcile subscriber projections: %w", err)
	}
	rows, err := tx.Query(ctx, `
		WITH candidates AS (
		  SELECT subscriber_id FROM insider_subscriber_projection_outbox
		  WHERE NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=insider_subscriber_projection_outbox.person_id) AND available_at <= $1 AND (
		    state='pending' OR (state='processing' AND (lease_until IS NULL OR lease_until <= $1))
		  )
		  ORDER BY updated_at,subscriber_id
		  FOR UPDATE SKIP LOCKED LIMIT $2
		), claimed AS (
		  UPDATE insider_subscriber_projection_outbox projection SET
		    state='processing',attempts=attempts+1,lease_until=$3,leased_by=$4,updated_at=$1
		  FROM candidates WHERE projection.subscriber_id=candidates.subscriber_id
		  RETURNING projection.subscriber_id::text,projection.person_id,projection.subscriber_tier,
		    projection.newsletter_status,projection.version,projection.state,projection.attempts,
		    projection.available_at,projection.lease_until,projection.leased_by,projection.last_error,
		    projection.as_of,projection.updated_at
		)
		SELECT * FROM claimed ORDER BY updated_at,subscriber_id
	`, now, maximum, now.Add(lease), worker)
	if err != nil {
		return nil, fmt.Errorf("claim subscriber projections: %w", err)
	}
	defer rows.Close()
	var projections []*SubscriberProjection
	for rows.Next() {
		projection := new(SubscriberProjection)
		if err := rows.Scan(&projection.SubscriberID, &projection.PersonID, &projection.SubscriberTier,
			&projection.NewsletterStatus, &projection.Version, &projection.State, &projection.Attempts,
			&projection.AvailableAt, &projection.LeaseUntil, &projection.LeasedBy, &projection.LastError,
			&projection.AsOf, &projection.UpdatedAt); err != nil {
			return nil, err
		}
		projections = append(projections, projection)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return projections, nil
}

func (store *PostgresStore) UpdateSubscriberProjection(ctx context.Context, update *SubscriberProjection) error {
	if update == nil || (update.State != "pending" && update.State != "sent") || strings.TrimSpace(update.LeasedBy) == "" {
		return errors.New("valid projection update is required")
	}
	command, err := store.pool.Exec(ctx, `
		UPDATE insider_subscriber_projection_outbox SET
		  state=$4,available_at=$5,lease_until=NULL,leased_by='',last_error=$6,updated_at=now()
		WHERE subscriber_id=$1::uuid AND version=$2 AND state='processing' AND leased_by=$3 AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=insider_subscriber_projection_outbox.person_id)
	`, update.SubscriberID, update.Version, update.LeasedBy, update.State, update.AvailableAt, boundedError(update.LastError))
	if err != nil {
		return err
	}
	if command.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
