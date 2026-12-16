package insider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

type sessionPersistence interface {
	putSession(context.Context, string, session) error
	getSession(context.Context, string, time.Time) (session, error)
	updateSession(context.Context, string, time.Time, func(*session) error) (session, error)
	deleteSession(context.Context, string) error
	putOAuthAttempt(context.Context, string, oauthAttempt) error
	takeOAuthAttempt(context.Context, string, string) (oauthAttempt, error)
	pruneSessions(context.Context, time.Time) error
}

func sessionHash(id string) []byte { hash := sha256.Sum256([]byte(id)); return hash[:] }

func (store *PostgresStore) putSession(ctx context.Context, id string, item session) error {
	raw, err := json.Marshal(item.User)
	if err != nil {
		return err
	}
	var verifiedAt *time.Time
	if !item.VerifiedAt.IsZero() {
		verifiedAt = &item.VerifiedAt
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO insider_sessions(token_hash,person_id,subscriber_id,profile,csrf,expires_at,oauth_token_cipher,verified_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, sessionHash(id), item.User.PersonID, item.User.SubscriberID, raw, item.CSRF, item.ExpiresAt, item.TokenCipher, verifiedAt)
	return err
}

const sessionSelect = `SELECT profile,csrf,expires_at,oauth_token_cipher,verified_at FROM insider_sessions s WHERE token_hash=$1 AND expires_at>$2
	 AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=s.person_id OR d.person_id IN (SELECT person_id FROM insider_subscribers WHERE id::text=s.subscriber_id))`

func scanSession(row pgx.Row) (session, error) {
	var item session
	var raw []byte
	var verifiedAt *time.Time
	err := row.Scan(&raw, &item.CSRF, &item.ExpiresAt, &item.TokenCipher, &verifiedAt)
	if err != nil {
		return item, err
	}
	err = json.Unmarshal(raw, &item.User)
	if verifiedAt != nil {
		item.VerifiedAt = *verifiedAt
	}
	return item, err
}

func (store *PostgresStore) getSession(ctx context.Context, id string, now time.Time) (session, error) {
	return scanSession(store.pool.QueryRow(ctx, sessionSelect, sessionHash(id), now))
}

func (store *PostgresStore) updateSession(ctx context.Context, id string, now time.Time, update func(*session) error) (session, error) {
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return session{}, err
	}
	defer tx.Rollback(ctx)
	// Match the account-deletion lock order before taking the session row lock.
	var personID string
	if err = tx.QueryRow(ctx, `SELECT person_id FROM insider_sessions WHERE token_hash=$1`, sessionHash(id)).Scan(&personID); err != nil {
		return session{}, err
	}
	if personID != "" {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, personID); err != nil {
			return session{}, err
		}
	}
	item, err := scanSession(tx.QueryRow(ctx, sessionSelect+` FOR UPDATE OF s`, sessionHash(id), now))
	if err != nil {
		return session{}, err
	}
	if err = update(&item); err != nil {
		return session{}, err
	}
	if !now.Before(item.ExpiresAt) {
		_, err = tx.Exec(ctx, `DELETE FROM insider_sessions WHERE token_hash=$1`, sessionHash(id))
	} else {
		var raw []byte
		raw, err = json.Marshal(item.User)
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE insider_sessions SET profile=$2,oauth_token_cipher=$3,verified_at=$4 WHERE token_hash=$1`, sessionHash(id), raw, item.TokenCipher, item.VerifiedAt)
		}
	}
	if err != nil {
		return session{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return session{}, err
	}
	return item, nil
}

func (store *PostgresStore) deleteSession(ctx context.Context, id string) error {
	_, err := store.pool.Exec(ctx, `DELETE FROM insider_sessions WHERE token_hash=$1`, sessionHash(id))
	return err
}

func (store *PostgresStore) putOAuthAttempt(ctx context.Context, id string, item oauthAttempt) error {
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO insider_oauth_attempts(token_hash,payload,expires_at) VALUES($1,$2,$3)`, sessionHash(id), raw, item.ExpiresAt)
	return err
}

// Match the browser's state before consuming once across processes. A stale
// callback must not remove the attempt started by a newer tab.
func (store *PostgresStore) takeOAuthAttempt(ctx context.Context, id, state string) (oauthAttempt, error) {
	var item oauthAttempt
	var raw []byte
	err := store.pool.QueryRow(ctx, `DELETE FROM insider_oauth_attempts WHERE token_hash=$1 AND payload->>'State'=$2 RETURNING payload`, sessionHash(id), state).Scan(&raw)
	if err != nil {
		return item, err
	}
	err = json.Unmarshal(raw, &item)
	return item, err
}

func (store *PostgresStore) pruneSessions(ctx context.Context, now time.Time) error {
	_, err := store.pool.Exec(ctx, `DELETE FROM insider_sessions s WHERE expires_at<=$1 OR EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=s.person_id OR d.person_id IN(SELECT person_id FROM insider_subscribers WHERE id::text=s.subscriber_id))`, now)
	if err != nil {
		return err
	}
	_, err = store.pool.Exec(ctx, `DELETE FROM insider_oauth_attempts WHERE expires_at<=$1`, now)
	return err
}
