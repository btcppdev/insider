package insider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

type sessionPersistence interface {
	putSession(context.Context, string, session) error
	getSession(context.Context, string, time.Time) (session, error)
	deleteSession(context.Context, string) error
	putOAuthAttempt(context.Context, string, oauthAttempt) error
	takeOAuthAttempt(context.Context, string) (oauthAttempt, error)
	pruneSessions(context.Context, time.Time) error
}

func sessionHash(id string) []byte { hash := sha256.Sum256([]byte(id)); return hash[:] }

func (store *PostgresStore) putSession(ctx context.Context, id string, item session) error {
	raw, err := json.Marshal(item.User)
	if err != nil {
		return err
	}
	_, err = store.pool.Exec(ctx, `INSERT INTO insider_sessions(token_hash,person_id,subscriber_id,profile,csrf,expires_at) VALUES($1,$2,$3,$4,$5,$6)`, sessionHash(id), item.User.PersonID, item.User.SubscriberID, raw, item.CSRF, item.ExpiresAt)
	return err
}

func (store *PostgresStore) getSession(ctx context.Context, id string, now time.Time) (session, error) {
	var item session
	var raw []byte
	err := store.pool.QueryRow(ctx, `SELECT profile,csrf,expires_at FROM insider_sessions s WHERE token_hash=$1 AND expires_at>$2
	 AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=s.person_id OR d.person_id IN (SELECT person_id FROM insider_subscribers WHERE id::text=s.subscriber_id))`, sessionHash(id), now).Scan(&raw, &item.CSRF, &item.ExpiresAt)
	if err != nil {
		return item, err
	}
	err = json.Unmarshal(raw, &item.User)
	return item, err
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

// DELETE RETURNING consumes the attempt once across processes, including failures.
func (store *PostgresStore) takeOAuthAttempt(ctx context.Context, id string) (oauthAttempt, error) {
	var item oauthAttempt
	var raw []byte
	err := store.pool.QueryRow(ctx, `DELETE FROM insider_oauth_attempts WHERE token_hash=$1 RETURNING payload`, sessionHash(id)).Scan(&raw)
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
