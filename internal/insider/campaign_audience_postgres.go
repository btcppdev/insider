package insider

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func (store *PostgresStore) CampaignAudience(ctx context.Context, deliveryID string) (*CampaignAudience, error) {
	audience := new(CampaignAudience)
	err := store.pool.QueryRow(ctx, `
		SELECT delivery_id::text,publication_id::text,idempotency_key,streams,delivery_mode,suppressed_count,frozen_at
		FROM insider_campaign_audiences WHERE delivery_id=$1::uuid
	`, strings.TrimSpace(deliveryID)).Scan(&audience.DeliveryID, &audience.PublicationID, &audience.IdempotencyKey,
		&audience.Streams, &audience.DeliveryMode, &audience.Suppressed, &audience.FrozenAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := store.pool.Query(ctx, `
		SELECT subscriber_id::text,email::text,shared_contact_id
		FROM insider_campaign_audience_recipients WHERE delivery_id=$1::uuid AND email::text <> '' ORDER BY email
	`, audience.DeliveryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var recipient CampaignRecipient
		if err := rows.Scan(&recipient.SubscriberID, &recipient.Email, &recipient.SharedContactID); err != nil {
			return nil, err
		}
		audience.Recipients = append(audience.Recipients, recipient)
	}
	return audience, rows.Err()
}

func (store *PostgresStore) FreezeCampaignAudience(ctx context.Context, audience *CampaignAudience) (*CampaignAudience, error) {
	if err := audience.Validate(); err != nil {
		return nil, err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var publicationID, destination, idempotencyKey string
	if err := tx.QueryRow(ctx, `
		SELECT publication_id::text,destination,idempotency_key FROM insider_deliveries
		WHERE id=$1::uuid FOR UPDATE
	`, audience.DeliveryID).Scan(&publicationID, &destination, &idempotencyKey); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if publicationID != audience.PublicationID || destination != string(DestinationEmail) || idempotencyKey != audience.IdempotencyKey {
		return nil, errors.New("campaign audience does not match its email delivery")
	}
	command, err := tx.Exec(ctx, `
		INSERT INTO insider_campaign_audiences(delivery_id,publication_id,idempotency_key,streams,delivery_mode,suppressed_count,frozen_at)
		VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7)
		ON CONFLICT(delivery_id) DO NOTHING
	`, audience.DeliveryID, audience.PublicationID, audience.IdempotencyKey, audience.Streams,
		audience.DeliveryMode, audience.Suppressed, audience.FrozenAt.UTC())
	if err != nil {
		return nil, err
	}
	if command.RowsAffected() == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return store.CampaignAudience(ctx, audience.DeliveryID)
	}
	for _, recipient := range audience.Recipients {
		// Serialize with preference changes. The next statement takes a fresh
		// snapshot after a concurrent preference transaction releases its lock.
		var subscriberID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM insider_subscribers WHERE id=$1::uuid FOR UPDATE`, recipient.SubscriberID).Scan(&subscriberID); err != nil {
			return nil, err
		}

		command, err := tx.Exec(ctx, `
			INSERT INTO insider_campaign_audience_recipients(delivery_id,subscriber_id,email,shared_contact_id)
			SELECT $1::uuid,subscriber.id,$3,$4 FROM insider_subscribers subscriber
			WHERE subscriber.id=$2::uuid AND subscriber.email=$3
		`, audience.DeliveryID, recipient.SubscriberID, recipient.Email, recipient.SharedContactID)
		if err != nil {
			return nil, err
		}
		if command.RowsAffected() != 1 {
			return nil, errors.New("campaign recipient is not an Insider subscriber")
		}
	}
	for _, recipient := range audience.Recipients {
		if err := queueSubscriberSuppressionsTx(ctx, tx, recipient.SubscriberID, time.Now().UTC()); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return store.CampaignAudience(ctx, audience.DeliveryID)
}
