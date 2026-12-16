package insider

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Digest binds review to the parsed content, attribution, access and reader choices.
// Database-assigned IDs and the wall clock do not change it.
func (plan *SubstackImportPlan) Digest() string {
	var records []string
	for _, post := range plan.Posts {
		records = append(records, "post:"+post.SourceID+":"+hex.EncodeToString(post.SourceChecksum[:]))
	}
	for _, sub := range plan.Subscribers {
		records = append(records, "subscriber:"+sub.SourceID+":"+hex.EncodeToString(sub.SourceChecksum[:]))
	}
	sort.Strings(records)
	digest, _ := importChecksum(records)
	return hex.EncodeToString(digest[:])
}

// ImportSubstack runs the entire reconciliation in one transaction. With commit
// false it performs the same writes and constraints, then rolls everything back.
// It never schedules a delivery or starts application workers.
func (store *PostgresStore) ImportSubstack(ctx context.Context, plan *SubstackImportPlan, actor, reviewedDigest string, commit bool) (*SubstackImportResult, error) {
	if plan == nil || plan.Blocking() {
		return nil, errors.New("resolve all selected import blockers before reconciliation")
	}
	if strings.TrimSpace(actor) == "" {
		return nil, errors.New("import actor is required")
	}
	if commit && reviewedDigest != plan.Digest() {
		return nil, errors.New("reviewed plan digest does not match this import")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SET LOCAL lock_timeout='10s'`); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-substack-import',0))`); err != nil {
		return nil, err
	}
	// Account locks precede subscriber locks, matching identity linking/deletion.
	emails := []string{}
	people := map[string]bool{}
	for _, s := range plan.Subscribers {
		emails = append(emails, s.Email)
		if s.PersonID != "" {
			return nil, errors.New("subscriber identity must be established by verified sign-in, not import configuration")
		}
	}
	for _, p := range plan.Posts {
		for _, a := range p.Publication.Authors {
			if a.PersonID != "" {
				people[a.PersonID] = true
			}
		}
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT person_id FROM insider_subscribers WHERE email=ANY($1::citext[]) AND person_id<>''`, emails)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		people[id] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	ids := []string{}
	for id := range people {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, id); err != nil {
			return nil, err
		}
	}
	var deleted bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=ANY($1))`, ids).Scan(&deleted); err != nil {
		return nil, err
	}
	if deleted {
		return nil, ErrAccountDeleted
	}
	result := new(SubstackImportResult)
	for _, item := range plan.Posts {
		localID, replay, err := importRecordTx(ctx, tx, "post", item.SourceID, item.SourceChecksum[:])
		if err != nil {
			return nil, err
		}
		if replay {
			var exists bool
			if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_publications WHERE id=$1::uuid)`, localID).Scan(&exists); err != nil {
				return nil, err
			}
			if !exists {
				return nil, errors.New("imported post is missing; reconcile manually")
			}
			result.PostsReplayed++
			continue
		}
		p := *item.Publication
		if p.ID != "" || p.Status != StatusPublished || p.Kind != KindArticle || p.PublishedAt == nil || p.PublishedAt.After(plan.GeneratedAt) {
			return nil, errors.New("this apply workflow accepts only already-published text articles")
		}
		p.Destinations = []Destination{DestinationWeb}
		p.EmailStreams = nil
		p.PublishAt = nil
		p.EmailSendAt = nil
		if err = p.Validate(); err != nil {
			return nil, fmt.Errorf("post %s: %w", item.SourceID, err)
		}
		var collision bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_publications WHERE slug=$1)`, p.Slug).Scan(&collision); err != nil {
			return nil, err
		}
		if collision {
			return nil, fmt.Errorf("post %s conflicts with an existing Insider URL; nothing was overwritten", item.SourceID)
		}
		if err = savePublication(ctx, tx, &p); err != nil {
			return nil, fmt.Errorf("insert post %s: %w", item.SourceID, err)
		}
		metadata, _ := json.Marshal(map[string]any{"source_file": item.SourceFile, "source_url": item.SourceURL, "published_at": p.PublishedAt})
		if err = writeImportRecordTx(ctx, tx, "post", item.SourceID, p.ID, item.SourceChecksum[:], actor, metadata); err != nil {
			return nil, err
		}
		result.PostsCreated++
	}
	for _, item := range plan.Subscribers {
		_, replay, err := importRecordTx(ctx, tx, "subscriber", item.SourceID, item.SourceChecksum[:])
		if err != nil {
			return nil, err
		}
		if replay {
			result.SubscribersReplayed++
			continue
		} // Preserve later opt-outs, edits and erasures.
		var id, person string
		err = tx.QueryRow(ctx, `SELECT id::text,person_id FROM insider_subscribers WHERE email=$1 FOR UPDATE`, item.Email).Scan(&id, &person)
		created := errors.Is(err, pgx.ErrNoRows)
		if created {
			err = tx.QueryRow(ctx, `INSERT INTO insider_subscribers(email,created_at) VALUES($1,$2) RETURNING id::text`, item.Email, item.ConsentedAt).Scan(&id)
			if err == nil {
				result.SubscribersCreated++
			}
		} else if err == nil {
			result.SubscribersMatched++
		}
		if err != nil {
			return nil, fmt.Errorf("subscriber %s could not be reconciled", item.SourceID)
		}
		if person != "" && !people[person] {
			return nil, errors.New("reader identity changed during import; rerun reconciliation")
		}
		for _, stream := range NewsletterStreams() {
			if _, err = tx.Exec(ctx, `INSERT INTO insider_subscription_preferences(subscriber_id,stream,status,delivery_mode,source) VALUES($1::uuid,$2,'never_selected','as_published','substack-import-unselected') ON CONFLICT DO NOTHING`, id, stream.ID); err != nil {
				return nil, err
			}
		}
		// Existing Insider choices are newer authority; only new readers receive
		// the explicitly reviewed legacy choices. Unknown choices stay unselected.
		if created {
			for _, stream := range item.Streams {
				status := "subscribed"
				var optedOut *time.Time
				if !item.Subscribed {
					status = "unsubscribed"
					optedOut = item.UnsubscribedAt
				}
				if _, err = tx.Exec(ctx, `UPDATE insider_subscription_preferences SET status=$3,source='substack-import',consented_at=$4,unsubscribed_at=$5,updated_at=$6 WHERE subscriber_id=$1::uuid AND stream=$2`, id, stream, status, item.ConsentedAt, optedOut, plan.GeneratedAt); err != nil {
					return nil, err
				}
				if _, err = tx.Exec(ctx, `INSERT INTO insider_subscription_events(subscriber_id,stream,previous_status,status,delivery_mode,source,occurred_at) VALUES($1::uuid,$2,'never_selected',$3,'as_published','substack-import',$4)`, id, stream, status, plan.GeneratedAt); err != nil {
					return nil, err
				}
			}
		}
		metadata, _ := json.Marshal(map[string]any{"subscribed": item.Subscribed, "consented_at": item.ConsentedAt, "unsubscribed_at": item.UnsubscribedAt, "streams": item.Streams, "source_sections": item.SourceSections, "plan": item.Plan, "plan_review_reason": item.PlanReviewReason, "paid_through": item.PaidThrough, "existing_preferences_preserved": !created})
		if err = writeImportRecordTx(ctx, tx, "subscriber", item.SourceID, id, item.SourceChecksum[:], actor, metadata); err != nil {
			return nil, err
		}
		if item.PaidThrough != nil {
			if !item.PaidThrough.After(item.ConsentedAt) {
				return nil, fmt.Errorf("subscriber %s has an invalid membership interval", item.SourceID)
			}
			state := "pending_identity"
			if !item.PaidThrough.After(plan.GeneratedAt) {
				state = "expired"
				result.LegacyMembershipsExpired++
			} else {
				result.LegacyMembershipsPending++
			}
			_, err = tx.Exec(ctx, `INSERT INTO insider_legacy_membership_imports(source_reference,subscriber_id,email,plan,started_at,paid_through,source_sha256,imported_by,reason,state) VALUES($1,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10)`, "substack:"+item.SourceID, id, item.Email, item.Plan, item.ConsentedAt, item.PaidThrough, item.SourceChecksum[:], actor, "Paid-through term from reviewed Substack export. "+item.PlanReviewReason, state)
			if err != nil {
				return nil, fmt.Errorf("subscriber %s membership evidence could not be recorded", item.SourceID)
			}
			result.LegacyMembershipsRecorded++
			if person != "" && state == "pending_identity" {
				n, err := resolveLegacyMembershipsTx(ctx, tx, id, person, plan.GeneratedAt)
				if err != nil {
					return nil, err
				}
				result.LegacyMembershipsResolved += n
				result.LegacyMembershipsPending -= n
			}
		}
	}
	if commit {
		if err = tx.Commit(ctx); err != nil {
			return nil, err
		}
	} else {
		if err = tx.Rollback(ctx); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func importRecordTx(ctx context.Context, tx pgx.Tx, kind, id string, checksum []byte) (string, bool, error) {
	var local string
	var previous []byte
	err := tx.QueryRow(ctx, `SELECT local_id::text,source_sha256 FROM insider_import_records WHERE source_system='substack' AND object_kind=$1 AND source_id=$2`, kind, id).Scan(&local, &previous)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !bytes.Equal(checksum, previous) {
		return "", false, fmt.Errorf("%s %s changed since its previous import; reconcile explicitly", kind, id)
	}
	return local, true, nil
}
func writeImportRecordTx(ctx context.Context, tx pgx.Tx, kind, sourceID, localID string, checksum []byte, actor string, metadata []byte) error {
	_, err := tx.Exec(ctx, `INSERT INTO insider_import_records(source_system,object_kind,source_id,local_id,source_sha256,imported_by,source_metadata) VALUES('substack',$1,$2,$3::uuid,$4,$5,$6::jsonb)`, kind, sourceID, localID, checksum, actor, metadata)
	return err
}

// Called only after a trusted identity flow has linked the subscriber's verified
// email. Neither an unverified email nor the import itself can claim an account.
func resolveLegacyMembershipsTx(ctx context.Context, tx pgx.Tx, subscriberID, personID string, now time.Time) (int, error) {
	if personID == "" {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `SELECT source_reference,started_at,paid_through,imported_by,reason FROM insider_legacy_membership_imports WHERE subscriber_id=$1::uuid AND state='pending_identity' FOR UPDATE`, subscriberID)
	if err != nil {
		return 0, err
	}
	type term struct {
		ref, actor, reason string
		start, end         time.Time
	}
	terms := []term{}
	for rows.Next() {
		var t term
		if err = rows.Scan(&t.ref, &t.start, &t.end, &t.actor, &t.reason); err != nil {
			rows.Close()
			return 0, err
		}
		terms = append(terms, t)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	resolved := 0
	for _, t := range terms {
		if !t.end.After(now) {
			if _, err = tx.Exec(ctx, `UPDATE insider_legacy_membership_imports SET state='expired' WHERE source_reference=$1`, t.ref); err != nil {
				return resolved, err
			}
			continue
		}
		var grantID string
		err = tx.QueryRow(ctx, `INSERT INTO insider_access_grants(person_id,benefit,source_kind,source_reference,policy_key,starts_at,ends_at,created_by,reason) VALUES($1,'membership','legacy_import',$2,'substack_paid_through',$3,$4,$5,$6) RETURNING id::text`, personID, t.ref, t.start, t.end, t.actor, t.reason).Scan(&grantID)
		if err != nil {
			return resolved, err
		}
		_, err = tx.Exec(ctx, `UPDATE insider_legacy_membership_imports SET state='resolved',person_id=$2,access_grant_id=$3::uuid,resolved_at=$4,resolved_by='verified-identity-link' WHERE source_reference=$1`, t.ref, personID, grantID, now)
		if err != nil {
			return resolved, err
		}
		resolved++
	}
	return resolved, nil
}
