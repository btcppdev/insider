package insider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type subscriberQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

const subscriberSelect = `SELECT id::text,person_id,email::text,shared_contact_id,paused_until,created_at,updated_at FROM insider_subscribers`

func (store *PostgresStore) GetOrCreateSubscriber(ctx context.Context, email, personID string) (*Subscriber, error) {
	email, personID = normalizeEmail(email), strings.TrimSpace(personID)
	if email == "" {
		return nil, errors.New("subscriber email is required")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if personID != "" {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, personID); err != nil {
			return nil, err
		}
		var deleted bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, personID).Scan(&deleted); err != nil {
			return nil, err
		}
		if deleted {
			return nil, ErrAccountDeleted
		}
	}

	var subscriberID, currentPersonID string
	err = tx.QueryRow(ctx, `SELECT id::text,person_id FROM insider_subscribers WHERE email=$1 FOR UPDATE`, email).Scan(&subscriberID, &currentPersonID)
	switch {
	case err == nil:
		var deleted bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, currentPersonID).Scan(&deleted); err != nil {
			return nil, err
		}
		if deleted {
			return nil, ErrAccountDeleted
		}

		if personID != "" && currentPersonID != "" && currentPersonID != personID {
			return nil, errors.New("email is already linked to another bitcoin++ account")
		}
		if personID != "" && currentPersonID == "" {
			if err := ensureSubscriberPersonAvailable(ctx, tx, subscriberID, personID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `UPDATE insider_subscribers SET person_id=$2,updated_at=now() WHERE id=$1::uuid`, subscriberID, personID); err != nil {
				return nil, err
			}
		}
	case errors.Is(err, pgx.ErrNoRows):
		if personID != "" {
			if err := ensureSubscriberPersonAvailable(ctx, tx, "", personID); err != nil {
				return nil, err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO insider_subscribers(email,person_id) VALUES($1,$2) RETURNING id::text`, email, personID).Scan(&subscriberID); err != nil {
			return nil, fmt.Errorf("create Insider subscriber: %w", err)
		}
	default:
		return nil, err
	}
	for _, stream := range NewsletterStreams() {
		if _, err := tx.Exec(ctx, `
			INSERT INTO insider_subscription_preferences(subscriber_id,stream,status,delivery_mode,source)
			VALUES($1::uuid,$2,'never_selected','as_published','initial')
			ON CONFLICT(subscriber_id,stream) DO NOTHING
		`, subscriberID, stream.ID); err != nil {
			return nil, fmt.Errorf("initialize Insider stream %s: %w", stream.ID, err)
		}
	}
	if personID != "" {
		if _, err := resolveLegacyMembershipsTx(ctx, tx, subscriberID, personID, time.Now().UTC()); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return store.subscriberByID(ctx, subscriberID)
}

func ensureSubscriberPersonAvailable(ctx context.Context, tx pgx.Tx, subscriberID, personID string) error {
	var existing string
	err := tx.QueryRow(ctx, `SELECT id::text FROM insider_subscribers WHERE person_id=$1 FOR UPDATE`, personID).Scan(&existing)
	if err == nil && existing != subscriberID {
		return errors.New("bitcoin++ account is already linked to another Insider subscriber")
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return nil
}

func (store *PostgresStore) SubscriberByPersonID(ctx context.Context, personID string) (*Subscriber, error) {
	return loadSubscriber(ctx, store.pool, subscriberSelect+` WHERE person_id=$1`, strings.TrimSpace(personID))
}

func (store *PostgresStore) SubscriberByID(ctx context.Context, subscriberID string) (*Subscriber, error) {
	return store.subscriberByID(ctx, strings.TrimSpace(subscriberID))
}

func (store *PostgresStore) subscriberByID(ctx context.Context, id string) (*Subscriber, error) {
	return loadSubscriber(ctx, store.pool, subscriberSelect+` WHERE id=$1::uuid`, id)
}

func loadSubscriber(ctx context.Context, target subscriberQuerier, query string, argument any) (*Subscriber, error) {
	subscriber := new(Subscriber)
	err := target.QueryRow(ctx, query, argument).Scan(
		&subscriber.ID, &subscriber.PersonID, &subscriber.Email, &subscriber.SharedContactID,
		&subscriber.PausedUntil, &subscriber.CreatedAt, &subscriber.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := target.Query(ctx, `
		SELECT stream,status,delivery_mode,source,consented_at,unsubscribed_at,updated_at
		FROM insider_subscription_preferences WHERE subscriber_id=$1::uuid ORDER BY stream
	`, subscriber.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var preference SubscriptionPreference
		if err := rows.Scan(&preference.Stream, &preference.Status, &preference.DeliveryMode, &preference.Source,
			&preference.ConsentedAt, &preference.UnsubscribedAt, &preference.UpdatedAt); err != nil {
			return nil, err
		}
		subscriber.Preferences = append(subscriber.Preferences, preference)
	}
	return subscriber, rows.Err()
}

// Serialize token and preference writes with deletion, always locking the
// subscriber before its token so confirmation and erasure cannot deadlock.
func lockLiveSubscriberTx(ctx context.Context, tx pgx.Tx, subscriberID string) error {
	var personID string
	if err := tx.QueryRow(ctx, `SELECT person_id FROM insider_subscribers WHERE id=$1::uuid FOR UPDATE`, subscriberID).Scan(&personID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var deleted bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, personID).Scan(&deleted); err != nil {
		return err
	}
	if deleted {
		return ErrAccountDeleted
	}
	return nil
}

func (store *PostgresStore) SaveSubscriberToken(ctx context.Context, token *SubscriberToken) error {
	if token == nil || len(token.TokenHash) != sha256.Size || strings.TrimSpace(token.Source) == "" {
		return errors.New("valid subscriber token is required")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockLiveSubscriberTx(ctx, tx, token.SubscriberID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO insider_subscriber_tokens(token_hash,subscriber_id,purpose,stream,source,expires_at,consumed_at,created_at)
		VALUES($1,$2::uuid,$3,$4,$5,$6,$7,$8)
	`, token.TokenHash, token.SubscriberID, token.Purpose, token.Stream, token.Source,
		token.ExpiresAt, token.ConsumedAt, token.CreatedAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) ConfirmSubscription(ctx context.Context, tokenHash []byte, now time.Time) (*Subscriber, error) {
	if len(tokenHash) != sha256.Size {
		return nil, ErrNotFound
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := requireOpenServiceTx(ctx, tx, now); err != nil {
		return nil, err
	}
	var subscriberID, stream, source string
	if err = tx.QueryRow(ctx, `SELECT subscriber_id::text FROM insider_subscriber_tokens WHERE token_hash=$1`, tokenHash).Scan(&subscriberID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err = lockLiveSubscriberTx(ctx, tx, subscriberID); err != nil {
		return nil, err
	}
	err = tx.QueryRow(ctx, `
		SELECT subscriber_id::text,stream,source FROM insider_subscriber_tokens
		WHERE token_hash=$1 AND purpose='confirmation' AND consumed_at IS NULL AND expires_at>$2
		FOR UPDATE
	`, tokenHash, now.UTC()).Scan(&subscriberID, &stream, &source)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var previous SubscriptionStatus
	var previousMode DeliveryMode
	var consentedAt *time.Time
	if err := tx.QueryRow(ctx, `
		SELECT status,delivery_mode,consented_at FROM insider_subscription_preferences
		WHERE subscriber_id=$1::uuid AND stream=$2 FOR UPDATE
	`, subscriberID, stream).Scan(&previous, &previousMode, &consentedAt); err != nil {
		return nil, err
	}
	now = now.UTC()
	if _, err := tx.Exec(ctx, `
		UPDATE insider_subscription_preferences SET status='subscribed',delivery_mode='as_published',
		  source=$3,consented_at=COALESCE(consented_at,$4),unsubscribed_at=NULL,updated_at=$4
		WHERE subscriber_id=$1::uuid AND stream=$2
	`, subscriberID, stream, source, now); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE insider_subscriber_tokens SET consumed_at=$2 WHERE token_hash=$1`, tokenHash, now); err != nil {
		return nil, err
	}
	if previous != SubscriptionSubscribed || previousMode != DeliveryAsPublished {
		if _, err := tx.Exec(ctx, `
			INSERT INTO insider_subscription_events(subscriber_id,stream,previous_status,status,delivery_mode,source,occurred_at)
			VALUES($1::uuid,$2,$3,'subscribed','as_published',$4,$5)
		`, subscriberID, stream, previous, source, now); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE insider_subscribers SET updated_at=$2 WHERE id=$1::uuid`, subscriberID, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return store.subscriberByID(ctx, subscriberID)
}

func (store *PostgresStore) SubscriberByPreferenceToken(ctx context.Context, tokenHash []byte, now time.Time) (*Subscriber, error) {
	if len(tokenHash) != sha256.Size {
		return nil, ErrNotFound
	}
	var subscriberID string
	err := store.pool.QueryRow(ctx, `
		SELECT subscriber_id::text FROM insider_subscriber_tokens
		WHERE token_hash=$1 AND purpose='preferences' AND expires_at>$2
	`, tokenHash, now.UTC()).Scan(&subscriberID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return store.subscriberByID(ctx, subscriberID)
}

func (store *PostgresStore) SaveSubscriberPreferences(ctx context.Context, subscriberID string, preferences []SubscriptionPreference, pausedUntil *time.Time, source string, now time.Time) error {
	return store.saveSubscriberPreferences(ctx, subscriberID, preferences, pausedUntil, source, now, nil)
}

func (store *PostgresStore) SaveSubscriberPreferencesVersioned(ctx context.Context, personID, subscriberID, version string, preferences []SubscriptionPreference, pausedUntil *time.Time, source string, now time.Time) error {
	return store.saveSubscriberPreferences(ctx, subscriberID, preferences, pausedUntil, source, now, &subscriberPreferenceGuard{PersonID: personID, Version: version})
}

func (store *PostgresStore) saveSubscriberPreferences(ctx context.Context, subscriberID string, preferences []SubscriptionPreference, pausedUntil *time.Time, source string, now time.Time, guard *subscriberPreferenceGuard) error {
	if err := validatePreferenceSet(preferences); err != nil {
		return err
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return errors.New("preference source is required")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := lockLiveSubscriberTx(ctx, tx, subscriberID); err != nil {
		return err
	}
	if guard != nil {
		subscriber, err := loadSubscriber(ctx, tx, subscriberSelect+` WHERE id=$1::uuid`, subscriberID)
		if err != nil {
			return err
		}
		if err := guard.check(subscriber); err != nil {
			return err
		}
	}
	closureErr := requireOpenServiceTx(ctx, tx, now)
	if closureErr != nil && !errors.Is(closureErr, ErrServiceClosed) {
		return closureErr
	}
	now = now.UTC()
	for _, updated := range preferences {
		var previous SubscriptionStatus
		var previousMode DeliveryMode
		var consentedAt *time.Time
		if err := tx.QueryRow(ctx, `
			SELECT status,delivery_mode,consented_at FROM insider_subscription_preferences
			WHERE subscriber_id=$1::uuid AND stream=$2 FOR UPDATE
		`, subscriberID, updated.Stream).Scan(&previous, &previousMode, &consentedAt); err != nil {
			return err
		}
		if closureErr != nil && updated.Status == SubscriptionSubscribed && previous != SubscriptionSubscribed {
			return ErrServiceClosed
		}
		var nextConsentedAt, nextUnsubscribedAt *time.Time
		switch updated.Status {
		case SubscriptionSubscribed:
			nextConsentedAt = consentedAt
			if nextConsentedAt == nil {
				value := now
				nextConsentedAt = &value
			}
		case SubscriptionUnsubscribed:
			nextConsentedAt = consentedAt
			value := now
			nextUnsubscribedAt = &value
		case SubscriptionNeverSelected:
		}
		if _, err := tx.Exec(ctx, `
			UPDATE insider_subscription_preferences SET status=$3,delivery_mode=$4,source=$5,
			  consented_at=$6,unsubscribed_at=$7,updated_at=$8
			WHERE subscriber_id=$1::uuid AND stream=$2
		`, subscriberID, updated.Stream, updated.Status, updated.DeliveryMode, source,
			nextConsentedAt, nextUnsubscribedAt, now); err != nil {
			return err
		}
		if previous != updated.Status || previousMode != updated.DeliveryMode {
			if _, err := tx.Exec(ctx, `
				INSERT INTO insider_subscription_events(subscriber_id,stream,previous_status,status,delivery_mode,source,occurred_at)
				VALUES($1::uuid,$2,$3,$4,$5,$6,$7)
			`, subscriberID, updated.Stream, previous, updated.Status, updated.DeliveryMode, source, now); err != nil {
				return err
			}
		}
	}
	if pausedUntil != nil {
		value := pausedUntil.UTC()
		pausedUntil = &value
	}
	if _, err := tx.Exec(ctx, `UPDATE insider_subscribers SET paused_until=$2,updated_at=$3 WHERE id=$1::uuid`, subscriberID, pausedUntil, now); err != nil {
		return err
	}
	if err := queueSubscriberSuppressionsTx(ctx, tx, subscriberID, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) EligibleSubscribers(ctx context.Context, streams []string, mode DeliveryMode, now time.Time) ([]*Subscriber, error) {
	if err := validateRecipientSelection(streams, mode); err != nil {
		return nil, err
	}
	rows, err := store.pool.Query(ctx, `
		SELECT DISTINCT subscriber.id::text
		FROM insider_subscribers subscriber
		JOIN insider_subscription_preferences preference ON preference.subscriber_id=subscriber.id
		WHERE NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=subscriber.person_id) AND preference.stream=ANY($1::text[]) AND preference.status='subscribed'
		  AND preference.delivery_mode=$2
		  AND (subscriber.paused_until IS NULL OR subscriber.paused_until<=$3)
		ORDER BY subscriber.id::text
	`, streams, mode, now.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	subscribers := make([]*Subscriber, 0, len(ids))
	for _, id := range ids {
		subscriber, err := store.subscriberByID(ctx, id)
		if err != nil {
			return nil, err
		}
		subscribers = append(subscribers, subscriber)
	}
	return subscribers, nil
}
