package insider

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/btcppdev/insider/internal/emaildirectory"
	"github.com/jackc/pgx/v5"
	"time"
)

func (server *Server) processEmailDirectory(ctx context.Context) error {
	if server.directory == nil {
		return nil
	}
	store, ok := server.store.(*PostgresStore)
	if !ok {
		return errors.New("email directory requires PostgreSQL")
	}
	rows, err := store.pool.Query(ctx, `SELECT s.id::text FROM insider_subscribers s LEFT JOIN insider_directory_links l ON l.subscriber_id=s.id WHERE s.email<>'' AND NOT EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=s.person_id) ORDER BY l.checked_at NULLS FIRST,s.id LIMIT 200`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var firstErr error
	for _, id := range ids {
		if err = server.syncDirectorySubscriber(ctx, store, id); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			store.pool.Exec(ctx, `INSERT INTO insider_directory_links VALUES($1,'',now()) ON CONFLICT(subscriber_id) DO UPDATE SET checked_at=now()`, id)
		}
	}
	return firstErr
}
func (server *Server) syncDirectorySubscriber(ctx context.Context, store *PostgresStore, id string) error {
	sub, err := store.SubscriberByID(ctx, id)
	if err != nil {
		return err
	}
	var proof string
	err = store.pool.QueryRow(ctx, `SELECT proof_id FROM insider_directory_accounts WHERE subscriber_id=$1`, id).Scan(&proof)
	if err == nil {
		account, accountErr := server.directory.VerifiedAccount(ctx, sub.Email, proof)
		if accountErr != nil {
			return accountErr
		}
		sub, err = store.GetOrCreateSubscriber(ctx, sub.Email, account.PersonID)
		if err != nil {
			return err
		}
		if _, err = store.pool.Exec(ctx, `DELETE FROM insider_directory_accounts WHERE subscriber_id=$1 AND proof_id=$2`, id, proof); err != nil {
			return err
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	// Resolve is an identity lookup, never an opt-in.
	var c *emaildirectory.Contact
	if sub.SharedContactID != "" {
		c, err = server.directory.Get(ctx, sub.SharedContactID)
	} else {
		c, err = server.directory.Resolve(ctx, sub.Email)
	}
	if err != nil {
		return err
	}
	var linked bool
	if err = store.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_directory_links WHERE subscriber_id=$1 AND contact_id<>'')`, id).Scan(&linked); err != nil {
		return err
	}
	rows, err := store.pool.Query(ctx, `SELECT p.stream,p.status,p.delivery_mode,coalesce(v.version,0),coalesce(c.request_key,'') FROM insider_subscription_preferences p LEFT JOIN insider_directory_versions v ON v.subscriber_id=p.subscriber_id AND v.stream=p.stream LEFT JOIN insider_directory_changes c ON c.subscriber_id=p.subscriber_id AND c.stream=p.stream WHERE p.subscriber_id=$1 ORDER BY p.stream`, id)
	if err != nil {
		return err
	}
	keys := map[string]string{}
	var changes []emaildirectory.Change
	var seed []emaildirectory.Change
	for rows.Next() {
		var stream, status, mode, key string
		var version int64
		if err = rows.Scan(&stream, &status, &mode, &version, &key); err != nil {
			rows.Close()
			return err
		}
		keys[stream] = key
		change := emaildirectory.Change{Newsletter: stream, Subscribed: status == "subscribed", ExpectedVersion: version, DeliveryMode: mode, PausedUntil: sub.PausedUntil}
		if status != "never_selected" {
			seed = append(seed, change)
		}
		if key != "" {
			changes = append(changes, change)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !linked && len(seed) > 0 {
		body, _ := json.Marshal(seed)
		c, err = server.directory.Change(ctx, c.ID, emaildirectory.Key("insider-import:"+id+":"+string(body)), seed, true)
	} else if linked && len(changes) > 0 {
		key := "insider-change:" + id
		for _, change := range changes {
			key += ":" + keys[change.Newsletter]
		}
		c, err = server.directory.Change(ctx, c.ID, emaildirectory.Key(key), changes, false)
		if errors.Is(err, emaildirectory.ErrConflict) {
			c, err = server.directory.Get(ctx, sub.SharedContactID)
			if err == nil {
				var optouts []emaildirectory.Change
				for _, change := range changes {
					if !change.Subscribed {
						change.ExpectedVersion = c.Membership(change.Newsletter).Version
						optouts = append(optouts, change)
					}
				}
				if len(optouts) > 0 {
					body, _ := json.Marshal(optouts)
					c, err = server.directory.Change(ctx, c.ID, emaildirectory.Key(key+":optouts:"+string(body)), optouts, false)
				}
			}
		}
	}
	if err != nil {
		return err
	}
	// An explicit local unsubscribe made before first synchronization must still
	// stop an existing central membership; imports alone never overwrite it.
	if !linked {
		var optouts []emaildirectory.Change
		for _, change := range changes {
			if !change.Subscribed {
				change.ExpectedVersion = c.Membership(change.Newsletter).Version
				optouts = append(optouts, change)
			}
		}
		if len(optouts) > 0 {
			body, _ := json.Marshal(optouts)
			c, err = server.directory.Change(ctx, c.ID, emaildirectory.Key("first-optout:"+id+":"+string(body)), optouts, false)
			if err != nil {
				return err
			}
		}
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockLiveSubscriberTx(ctx, tx, id); err != nil {
		return err
	}
	// Fence changes made while the remote request was in flight.
	for stream, key := range keys {
		var current string
		if err = tx.QueryRow(ctx, `SELECT coalesce((SELECT request_key FROM insider_directory_changes WHERE subscriber_id=$1 AND stream=$2),'')`, id, stream).Scan(&current); err != nil {
			return err
		}
		if current != key {
			return nil
		}
	}
	if _, err = tx.Exec(ctx, `SELECT set_config('insider.directory_apply','yes',true)`); err != nil {
		return err
	}
	var pause *time.Time
	for _, m := range c.Memberships {
		if !validNewsletterStream(m.Newsletter) {
			continue
		}
		if m.PausedUntil != nil && (pause == nil || pause.Before(*m.PausedUntil)) {
			pause = m.PausedUntil
		}
		_, err = tx.Exec(ctx, `UPDATE insider_subscription_preferences SET status=$3,delivery_mode=$4,source='central-directory',consented_at=CASE WHEN $3='subscribed' THEN coalesce(consented_at,now()) ELSE consented_at END,unsubscribed_at=CASE WHEN $3='unsubscribed' THEN coalesce(unsubscribed_at,now()) END,updated_at=now() WHERE subscriber_id=$1 AND stream=$2`, id, m.Newsletter, m.Status, m.DeliveryMode)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO insider_directory_versions VALUES($1,$2,$3) ON CONFLICT(subscriber_id,stream) DO UPDATE SET version=excluded.version`, id, m.Newsletter, m.Version); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, `UPDATE insider_subscribers SET shared_contact_id=$2,paused_until=$3 WHERE id=$1`, id, c.ID, pause); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO insider_directory_links VALUES($1,$2,now()) ON CONFLICT(subscriber_id) DO UPDATE SET contact_id=excluded.contact_id,checked_at=now()`, id, c.ID); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM insider_directory_changes WHERE subscriber_id=$1`, id); err != nil {
		return err
	}
	if err = queueSubscriberSuppressionsTx(ctx, tx, id, time.Now()); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (server *Server) directoryAllowed(ctx context.Context, email string, streams []string) (bool, error) {
	if server.directory == nil {
		return true, nil
	}
	store, ok := server.store.(*PostgresStore)
	if !ok {
		return false, errors.New("email directory requires PostgreSQL")
	}
	var pending bool
	if err := store.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_directory_changes c JOIN insider_subscribers s ON s.id=c.subscriber_id WHERE s.email=$1) OR NOT EXISTS(SELECT 1 FROM insider_directory_links l JOIN insider_subscribers s ON s.id=l.subscriber_id WHERE s.email=$1)`, email).Scan(&pending); err != nil {
		return false, err
	}
	if pending {
		return false, errors.New("email directory synchronization pending")
	}
	var contactID string
	if err := store.pool.QueryRow(ctx, `SELECT shared_contact_id FROM insider_subscribers WHERE email=$1`, email).Scan(&contactID); err != nil {
		return false, err
	}
	c, err := server.directory.Get(ctx, contactID)
	if err != nil {
		return false, err
	}
	for _, stream := range streams {
		m := c.Membership(stream)
		if m.Allowed(time.Now()) && m.DeliveryMode == "as_published" {
			return true, nil
		}
	}
	return false, nil
}
