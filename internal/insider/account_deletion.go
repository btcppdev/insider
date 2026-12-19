package insider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"time"
)

var ErrAccountDeleted = errors.New("account is deleted")

// BeginAccountDeletion retains a durable pending event and redacts public profile
// presentation. It deliberately does not acknowledge completed account erasure.
func validAccountDeletionIdentity(personID, eventID string) bool {
	return personID != "" && len(personID) <= 200 && strings.TrimSpace(personID) == personID && !strings.ContainsAny(personID, "\r\n\x00") && eventID == "account-deleted:"+personID
}
func redactCredit(credit *PublicAccessCredit, deleted map[string]time.Time) {
	if credit != nil {
		if _, ok := deleted[credit.PersonID]; ok {
			credit.PublicID = ""
			credit.ProfileURL = ""
		}
	}
}
func redactPublicationAttribution(publication *Publication, deleted map[string]time.Time) {
	if publication == nil {
		return
	}
	contributors := make([]Author, 0, len(publication.Contributors))
	for _, person := range publication.Contributors {
		if _, removed := deleted[person.PersonID]; !removed {
			contributors = append(contributors, person)
		}
	}
	publication.Contributors = contributors
	redactPublicationAttribution(publication.PendingRevision, deleted)
	for i := range publication.Authors {
		if _, ok := deleted[publication.Authors[i].PersonID]; ok {
			publication.Authors[i].PublicID = ""
			publication.Authors[i].ProfileURL = ""
			publication.Authors[i].PhotoURL = ""
		}
	}
	redactCredit(publication.PublicAccessCredit, deleted)
	for i := range publication.PublicAccessCredits {
		redactCredit(&publication.PublicAccessCredits[i], deleted)
	}
}
func (store *MemoryStore) BeginAccountDeletion(_ context.Context, personID, eventID string, now time.Time) error {
	if !validAccountDeletionIdentity(personID, eventID) || now.IsZero() {
		return errors.New("invalid account deletion event")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, ok := store.accountDeletions[personID]; !ok {
		store.accountDeletions[personID] = now.UTC()
		store.accountDeletionJobs[personID] = &AccountDeletionJob{PersonID: personID, EventID: eventID, RequestedAt: now.UTC(), AvailableAt: now.UTC()}
	}
	for key, checkout := range store.funnelCheckouts {
		if checkout.PersonID == personID {
			for eventKey, event := range store.funnelEvents {
				if event.JourneyID == checkout.JourneyID {
					delete(store.funnelEvents, eventKey)
				}
			}
			delete(store.funnelCheckouts, key)
		}
	}
	for key, payment := range store.funnelPayments {
		if payment.PersonID == personID {
			delete(store.funnelPayments, key)
		}
	}
	for _, events := range store.billingLifecycle {
		for revision, event := range events {
			if event.PersonID == personID {
				event.BuyerEmail = ""
				events[revision] = event
			}
		}
	}
	for _, job := range store.transactionalEmails {
		linked := store.subscribers[job.Message.SubscriberID]
		if job.Message.PersonID == personID || (linked != nil && linked.PersonID == personID) {
			if job.ErasedAt == nil {
				stamp := now.UTC()
				job.ErasedAt = &stamp
				job.State = transactionalEmailErased
				job.LeaseUntil = nil
				job.LeasedBy = ""
				job.LastError = ""
				job.Message.Recipient.Email = ""
				job.Message.Subject = ""
				job.Message.Text = ""
				job.Message.HTML = ""
				job.UpdatedAt = stamp
			}
			key := "insider:" + job.Message.IdempotencyKey
			if store.mailerErasures[key] == nil {
				store.mailerErasures[key] = &MailerErasure{JobKey: key, AvailableAt: now}
			}
			if store.mailerSuppressions[key] == nil {
				store.mailerSuppressions[key] = &MailerSuppression{JobKey: key, AvailableAt: now}
			}
		}
	}
	for _, subscriber := range store.subscribers {
		if subscriber.PersonID == personID {
			store.queueSubscriberSuppressionsLocked(subscriber.ID, now)
			for _, audience := range store.campaignAudiences {
				for i := range audience.Recipients {
					if audience.Recipients[i].SubscriberID == subscriber.ID {
						audience.Recipients[i].Email = ""
						audience.Recipients[i].SharedContactID = ""
					}
				}
			}
			delete(store.subscriberEmails, subscriber.Email)
			delete(store.subscriberProjections, subscriber.ID)
			for hash, signup := range store.checkoutSignups {
				if signup.SubscriberID == subscriber.ID {
					delete(store.checkoutSignups, hash)
				}
			}
			for hash, token := range store.subscriberTokens {
				if token.SubscriberID == subscriber.ID {
					delete(store.subscriberTokens, hash)
				}
			}
			subscriber.Email = ""
			subscriber.SharedContactID = ""
			subscriber.PausedUntil = nil
			subscriber.UpdatedAt = now.UTC()
		}
	}
	identities := []string{personID}
	for _, subscriber := range store.subscribers {
		if subscriber.PersonID == personID {
			identities = append(identities, subscriber.ID)
		}
	}
	for _, identity := range identities {
		store.deletedTrackingRecipients[trackingRecipientHash(identity)] = true
	}
	for token, events := range store.opens {
		kept := make([]OpenEvent, 0, len(events))
		for _, event := range events {
			if !store.deletedTrackingRecipients[event.RecipientHash] {
				kept = append(kept, event)
				continue
			}
			stats := store.stats[event.PublicationID]
			stats.TotalOpens--
			store.stats[event.PublicationID] = stats
		}
		if len(kept) == 0 && len(events) > 0 {
			stats := store.stats[events[0].PublicationID]
			stats.UniqueOpens--
			store.stats[events[0].PublicationID] = stats
			delete(store.opens, token)
		} else {
			store.opens[token] = kept
		}
	}
	for id, event := range store.openAccessEvents {
		redactCredit(event.PublicCredit, store.accountDeletions)
		store.openAccessEvents[id] = event
	}
	for _, receipt := range store.receipts {
		if receipt.PersonID == personID {
			receipt.BuyerEmail = ""
		}
	}
	for _, deliveries := range store.deliveries {
		for _, delivery := range deliveries {
			if delivery.Destination == DestinationEmail {
				delivery.Payload = store.redactEmailPayloadLocked(delivery.ID, delivery.Payload)
			}
		}
	}
	for _, publication := range store.publications {
		redactPublicationAttribution(publication, store.accountDeletions)
	}
	for _, campaign := range store.openAccessCampaigns {
		for i := range campaign.NamedContributors {
			redactCredit(&campaign.NamedContributors[i], store.accountDeletions)
		}
	}
	if job := store.accountDeletionJobs[personID]; job != nil {
		job.LocalCleaned = true
	}
	return nil
}
func (store *PostgresStore) BeginAccountDeletion(ctx context.Context, personID, eventID string, now time.Time) error {
	if !validAccountDeletionIdentity(personID, eventID) || now.IsZero() {
		return errors.New("invalid account deletion event")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, personID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_account_deletions(person_id,event_id,requested_at) VALUES($1,$2,$3) ON CONFLICT(person_id) DO NOTHING`, personID, eventID, now.UTC())
	if err != nil {
		return err
	}
	// Keep campaign/publication lock order consistent with contribution writes.
	_, err = tx.Exec(ctx, `UPDATE insider_open_access_campaigns SET named_contributors=insider_redact_deleted_attribution(named_contributors) WHERE named_contributors @> jsonb_build_array(jsonb_build_object('person_id',$1::text))`, personID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_publications SET authors=insider_redact_deleted_attribution(authors),public_access_credit=insider_redact_deleted_attribution(public_access_credit),public_access_credits=insider_redact_deleted_attribution(public_access_credits)
 WHERE authors @> jsonb_build_array(jsonb_build_object('PersonID',$1::text)) OR public_access_credit->>'person_id'=$1 OR public_access_credits @> jsonb_build_array(jsonb_build_object('person_id',$1::text)) OR contributors @> jsonb_build_array(jsonb_build_object('PersonID',$1::text)) OR pending_revision IS NOT NULL`, personID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_open_access_contribution_events SET public_credit=insider_redact_deleted_attribution(public_credit) WHERE person_id=$1`, personID)
	if err != nil {
		return err
	}
	// Lock each linked subscriber before scanning frozen audiences. A freeze
	// that held this lock first becomes visible to the following statement;
	// a later freeze sees the deletion and queues its own stop marker.
	rows, err := tx.Query(ctx, `SELECT id::text FROM insider_subscribers WHERE person_id=$1 ORDER BY id FOR UPDATE`, personID)
	if err != nil {
		return err
	}
	var subscribers []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		subscribers = append(subscribers, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	hashes := []string{trackingRecipientHash(personID)}
	for _, id := range subscribers {
		hashes = append(hashes, trackingRecipientHash(id))
	}
	sort.Strings(hashes)
	for _, hash := range hashes {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-open:'||$1,0))`, hash); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO insider_deleted_tracking_recipients(recipient_hash) VALUES($1) ON CONFLICT DO NOTHING`, hash); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM insider_email_open_events WHERE recipient_hash=$1`, hash); err != nil {
			return err
		}
	}
	for _, id := range subscribers {
		if err = queueSubscriberSuppressionsTx(ctx, tx, id, now); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `WITH marked AS (
 INSERT INTO insider_mailer_erasures(job_key) SELECT 'insider:'||idempotency_key FROM insider_transactional_email_outbox WHERE person_id=$1 OR subscriber_id IN (SELECT id::text FROM insider_subscribers WHERE person_id=$1) ON CONFLICT(job_key) DO NOTHING)
 INSERT INTO insider_mailer_suppressions(job_key) SELECT 'insider:'||idempotency_key FROM insider_transactional_email_outbox WHERE person_id=$1 OR subscriber_id IN (SELECT id::text FROM insider_subscribers WHERE person_id=$1) ON CONFLICT(job_key) DO NOTHING`, personID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_transactional_email_outbox SET recipient_email='',subject='',text_body='',html_body='',state='erased',erased_at=$2,lease_until=NULL,leased_by='',last_error='',updated_at=$2
 WHERE erased_at IS NULL AND (person_id=$1 OR subscriber_id IN (SELECT id::text FROM insider_subscribers WHERE person_id=$1))`, personID, now.UTC())
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_campaign_audience_recipients SET email='',shared_contact_id='' WHERE subscriber_id IN (SELECT id FROM insider_subscribers WHERE person_id=$1)`, personID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_receipts SET buyer_email='' WHERE person_id=$1`, personID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_legacy_membership_imports SET email='' WHERE person_id=$1 OR subscriber_id IN (SELECT id FROM insider_subscribers WHERE person_id=$1)`, personID)
	if err != nil {
		return err
	}
	for _, table := range []string{"insider_checkout_signups", "insider_subscriber_tokens", "insider_subscriber_projection_outbox", "insider_directory_accounts", "insider_directory_changes", "insider_directory_versions", "insider_directory_links"} {
		if _, err = tx.Exec(ctx, `DELETE FROM `+table+` WHERE subscriber_id IN (SELECT id FROM insider_subscribers WHERE person_id=$1)`, personID); err != nil {
			return err
		}
	}
	// Preserve subscriber identity for suppression and stale-worker checks, but
	// release the contact address so a future signup cannot inherit this account.
	_, err = tx.Exec(ctx, `UPDATE insider_subscribers SET email='',shared_contact_id='',paused_until=NULL,updated_at=$2 WHERE person_id=$1`, personID, now.UTC())
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return err
	}
	// Do not acquire delivery locks while holding subscriber locks: audience
	// freezing acquires those in the opposite order. The pending deletion and
	// erasure markers are durable first; retries finish this second phase.
	_, err = store.pool.Exec(ctx, `UPDATE insider_deliveries d SET payload=insider_redact_email_payload(d.id,d.payload)
 WHERE d.destination='email' AND EXISTS(SELECT 1 FROM insider_campaign_audience_recipients r JOIN insider_subscribers s ON s.id=r.subscriber_id WHERE r.delivery_id=d.id AND s.person_id=$1)`, personID)
	if err != nil {
		return err
	}
	_, err = store.pool.Exec(ctx, `UPDATE insider_account_deletions SET local_cleaned_at=COALESCE(local_cleaned_at,now()) WHERE person_id=$1`, personID)
	return err
}

func (store *MemoryStore) AccountDeleted(_ context.Context, personID string) (bool, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	_, deleted := store.accountDeletions[personID]
	return deleted, nil
}
func (store *PostgresStore) AccountDeleted(ctx context.Context, personID string) (bool, error) {
	var deleted bool
	err := store.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, personID).Scan(&deleted)
	return deleted, err
}

func (server *Server) sessionUserAllowed(ctx context.Context, user *User) (bool, error) {
	if user == nil {
		return false, nil
	}
	if user.PersonID != "" {
		deleted, err := server.store.AccountDeleted(ctx, user.PersonID)
		if err != nil || deleted {
			return false, err
		}
	}
	if user.SubscriberID != "" {
		subscriber, err := server.store.SubscriberByID(ctx, user.SubscriberID)
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if subscriber.PersonID != "" {
			deleted, err := server.store.AccountDeleted(ctx, subscriber.PersonID)
			if err != nil || deleted {
				return false, err
			}
		}
	}
	return true, nil
}

func trackingRecipientHash(identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:12])
}
