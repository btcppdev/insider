package insider

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const giftLinkSelect = `SELECT l.id::text,l.publication_id::text,l.person_id,l.created_at,p.title,p.slug,
  coalesce((SELECT sum(e.quantity) FROM insider_gift_purchase_events e WHERE e.link_id=l.id AND e.event_kind='settled'),0),
  (SELECT count(*) FROM insider_gift_claims c WHERE c.link_id=l.id),
  coalesce((SELECT sum(e.quantity-(SELECT count(*) FROM insider_gift_claims c WHERE c.settlement_id=e.event_id))
    FROM insider_gift_purchase_events e WHERE e.link_id=l.id AND e.event_kind='settled'
    AND NOT EXISTS(SELECT 1 FROM insider_gift_purchase_events r WHERE r.reverses_event_id=e.event_id)),0),
  (SELECT count(*) FROM insider_member_gift_claims c WHERE c.link_id=l.id)
  FROM insider_gift_links l JOIN insider_publications p ON p.id=l.publication_id`

func scanGiftLink(row rowScanner) (*GiftLink, error) {
	link := new(GiftLink)
	err := row.Scan(&link.ID, &link.PublicationID, &link.PersonID, &link.CreatedAt, &link.Title, &link.Slug, &link.Purchased, &link.Claimed, &link.Remaining, &link.MemberClaimed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return link, err
}

func (s *PostgresStore) EnsureGiftLink(ctx context.Context, publicationID, personID string) (*GiftLink, error) {
	if !validUUID(publicationID) || strings.TrimSpace(personID) == "" {
		return nil, ErrNotFound
	}
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO insider_gift_links(id,publication_id,person_id,created_at) VALUES($1::uuid,$2::uuid,$3,$4)
    ON CONFLICT(publication_id,person_id) DO UPDATE SET person_id=excluded.person_id RETURNING id::text`, randomUUID(), publicationID, personID, time.Now().UTC()).Scan(&id)
	if err != nil {
		return nil, err
	}
	return s.GiftLink(ctx, id)
}

func (s *PostgresStore) GiftLink(ctx context.Context, id string) (*GiftLink, error) {
	if !validUUID(id) {
		return nil, ErrNotFound
	}
	link, err := scanGiftLink(s.pool.QueryRow(ctx, giftLinkSelect+` WHERE l.id=$1::uuid`, id))
	if err != nil {
		return nil, err
	}
	a, err := s.MemberGiftAllowance(ctx, link.PersonID, time.Now().UTC())
	link.MemberRemaining = a.Remaining
	return link, err
}

func (s *PostgresStore) GiftLinksByPerson(ctx context.Context, personID string) ([]*GiftLink, error) {
	rows, err := s.pool.Query(ctx, giftLinkSelect+` WHERE l.person_id=$1 ORDER BY l.created_at DESC,l.id`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var links []*GiftLink
	for rows.Next() {
		link, err := scanGiftLink(rows)
		if err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	a, err := s.MemberGiftAllowance(ctx, personID, time.Now().UTC())
	for _, link := range links {
		link.MemberRemaining = a.Remaining
	}
	return links, err
}

func loadGiftEvents(ctx context.Context, tx pgx.Tx, linkID string) (map[string]GiftPurchaseEvent, error) {
	rows, err := tx.Query(ctx, `SELECT event_id,link_id::text,publication_id::text,person_id,source_reference,event_kind,quantity,include_buyer,amount_cents,coalesce(reverses_event_id,''),access_action,occurred_at,coalesce(contribution_publication_id::text,'') FROM insider_gift_purchase_events WHERE link_id=$1::uuid`, linkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make(map[string]GiftPurchaseEvent)
	for rows.Next() {
		var e GiftPurchaseEvent
		if err := rows.Scan(&e.EventID, &e.LinkID, &e.PublicationID, &e.PersonID, &e.SourceReference, &e.Kind, &e.Quantity, &e.IncludeBuyer, &e.AmountCents, &e.ReversesEventID, &e.AccessAction, &e.OccurredAt, &e.ContributionPublicationID); err != nil {
			return nil, err
		}
		events[e.EventID] = e
	}
	return events, rows.Err()
}

func (s *PostgresStore) ApplyGiftPurchaseEvent(ctx context.Context, event GiftPurchaseEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Fulfillment and redemption share this lock so a refund cannot race a claim.
	var link GiftLink
	err = tx.QueryRow(ctx, `SELECT id::text,publication_id::text,person_id FROM insider_gift_links WHERE id=$1::uuid FOR UPDATE`, event.LinkID).Scan(&link.ID, &link.PublicationID, &link.PersonID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	events, err := loadGiftEvents(ctx, tx, link.ID)
	if err != nil {
		return err
	}
	if prior, exists := events[event.EventID]; exists {
		if !sameGiftEvent(prior, event) {
			return ErrOpenAccessConflict
		}
		return tx.Commit(ctx)
	}
	if err := validateGiftEvent(event, &link, events); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_gift_purchase_events(event_id,link_id,publication_id,person_id,source_reference,event_kind,quantity,include_buyer,amount_cents,reverses_event_id,access_action,occurred_at,contribution_publication_id)
    VALUES($1,$2::uuid,$3::uuid,$4,$5,$6,$7,$8,$9,NULLIF($10,''),$11,$12,NULLIF($13,'')::uuid)`, event.EventID, event.LinkID, event.PublicationID, event.PersonID, event.SourceReference, event.Kind, event.Quantity, event.IncludeBuyer, event.AmountCents, event.ReversesEventID, event.AccessAction, event.OccurredAt, event.ContributionPublicationID)
	if err != nil {
		return err
	}
	if event.Kind == OpenAccessSettled && event.IncludeBuyer {
		if err := insertGiftGrant(ctx, tx, giftAccessGrant(event.PublicationID, event.PersonID, event.SourceReference+":buyer", event.OccurredAt)); err != nil {
			return err
		}
	}
	if event.Kind == OpenAccessReversed && event.AccessAction == "revoke" {
		_, err = tx.Exec(ctx, `UPDATE insider_access_grants SET revoked_at=$2,revoked_by='commerce',revocation_reason=$3
      WHERE revoked_at IS NULL AND (id IN (SELECT grant_id FROM insider_gift_claims WHERE settlement_id=$1)
      OR (source_kind='commerce' AND source_reference=$4))`, event.ReversesEventID, event.OccurredAt, "gift purchase reversal "+event.EventID, event.SourceReference+":buyer")
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func insertGiftGrant(ctx context.Context, tx pgx.Tx, grant *AccessGrant) error {
	_, err := tx.Exec(ctx, `INSERT INTO insider_access_grants(id,person_id,benefit,publication_id,source_kind,source_reference,policy_key,starts_at,created_at,created_by,reason)
    VALUES($1::uuid,$2,'article',$3::uuid,$6,$4,$7,$5,$5,$8,$9)`, grant.ID, grant.PersonID, grant.PublicationID, grant.SourceReference, grant.StartsAt, grant.SourceKind, grant.PolicyKey, grant.CreatedBy, grant.Reason)
	return err
}

func (s *PostgresStore) ClaimGiftRead(ctx context.Context, linkID, personID string, now time.Time) (bool, error) {
	if !validUUID(linkID) || strings.TrimSpace(personID) == "" {
		return false, ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Lock both accounts in a stable order. This serializes the owner's shared
	// monthly budget across articles, prevents duplicate recipient access across
	// links, and coordinates with deletion without reciprocal-gifting deadlocks.
	var ownerID string
	err = tx.QueryRow(ctx, `SELECT person_id FROM insider_gift_links WHERE id=$1::uuid`, linkID).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	people := []string{personID, ownerID}
	sort.Strings(people)
	for _, id := range people {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, id); err != nil {
			return false, err
		}
	}
	if current := time.Now().UTC(); current.After(now) {
		now = current
	}
	var publicationID string
	err = tx.QueryRow(ctx, `SELECT publication_id::text FROM insider_gift_links WHERE id=$1::uuid FOR UPDATE`, linkID).Scan(&publicationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	var publication Publication
	err = tx.QueryRow(ctx, `SELECT status,access,public_at FROM insider_publications WHERE id=$1::uuid`, publicationID).Scan(&publication.Status, &publication.Access, &publication.PublicAt)
	if err != nil {
		return false, err
	}
	var blocked bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)
    OR EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at <= $2)`, personID, now).Scan(&blocked)
	if err != nil {
		return false, err
	}
	if blocked || publication.Status != StatusPublished {
		return false, ErrGiftUnavailable
	}
	if publication.EffectiveAccess(now) == AccessPublic {
		return false, tx.Commit(ctx)
	}
	var access bool
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_access_grants WHERE person_id=$1 AND revoked_at IS NULL AND starts_at <= $3
    AND (ends_at IS NULL OR ends_at>$3) AND (benefit='membership' OR (benefit='article' AND publication_id=$2::uuid)))`, personID, publicationID, now).Scan(&access)
	if err != nil {
		return false, err
	}
	if access {
		return false, tx.Commit(ctx)
	}
	allowance, err := loadMemberGiftAllowance(ctx, tx, ownerID, now)
	if err != nil {
		return false, err
	}
	if allowance.Remaining > 0 && ownerID != personID {
		grant := memberGiftAccessGrant(publicationID, personID, ownerID, now)
		if err = insertGiftGrant(ctx, tx, grant); err != nil {
			return false, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO insider_member_gift_claims(grant_id,link_id,owner_id,person_id,period_start,slot,claimed_at)
		  VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7)`, grant.ID, linkID, ownerID, personID, allowance.PeriodStart, allowance.Used+1, now)
		if err != nil {
			return false, err
		}
		return true, tx.Commit(ctx)
	}
	var settlementID string
	err = tx.QueryRow(ctx, `SELECT e.event_id FROM insider_gift_purchase_events e WHERE e.link_id=$1::uuid AND e.event_kind='settled'
    AND NOT EXISTS(SELECT 1 FROM insider_gift_purchase_events r WHERE r.reverses_event_id=e.event_id)
    AND e.quantity>(SELECT count(*) FROM insider_gift_claims c WHERE c.settlement_id=e.event_id)
    ORDER BY e.occurred_at,e.event_id LIMIT 1`, linkID).Scan(&settlementID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrGiftExhausted
	}
	if err != nil {
		return false, err
	}
	grant := giftAccessGrant(publicationID, personID, "gift:"+randomUUID(), now)
	if err := insertGiftGrant(ctx, tx, grant); err != nil {
		return false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_gift_claims(grant_id,link_id,person_id,settlement_id,claimed_at) VALUES($1::uuid,$2::uuid,$3,$4,$5)`, grant.ID, linkID, personID, settlementID, now)
	if err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}
