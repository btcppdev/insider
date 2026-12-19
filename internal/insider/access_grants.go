package insider

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type AccessBenefit string
type AccessSourceKind string

const (
	BenefitMembership AccessBenefit = "membership"
	BenefitArticle    AccessBenefit = "article"

	AccessSourceCommerce     AccessSourceKind = "commerce"
	AccessSourceManual       AccessSourceKind = "manual"
	AccessSourceLegacyImport AccessSourceKind = "legacy_import"
	AccessSourceBTCPPBenefit AccessSourceKind = "btcpp_benefit"
	AccessSourcePromotion    AccessSourceKind = "promotion"

	AccessPolicyPaidMembership  = "paid_membership"
	AccessPolicyArticlePurchase = "article_purchase"
	AccessPolicyComplimentary   = "complimentary"
	AccessPolicyTrial           = "trial"
	AccessPolicySubstackImport  = "substack_paid_through"
	AccessPolicyTicketBundle    = "ticket_bundle"
	AccessPolicyContributor     = "contributor"
)

var (
	ErrAccessGrantConflict = errors.New("access grant source already exists with different details")
	ErrCommerceGrant       = errors.New("commerce access can only be changed by a verified commerce event")
)

type AccessGrant struct {
	ID               string
	PersonID         string
	Benefit          AccessBenefit
	PublicationID    string
	SourceKind       AccessSourceKind
	SourceReference  string
	PolicyKey        string
	StartsAt         time.Time
	EndsAt           *time.Time
	CreatedBy        string
	Reason           string
	CreatedAt        time.Time
	RevokedAt        *time.Time
	RevokedBy        string
	RevocationReason string
}

func (grant *AccessGrant) activeAt(now time.Time) bool {
	return grant != nil && grant.RevokedAt == nil && !grant.StartsAt.After(now) && (grant.EndsAt == nil || grant.EndsAt.After(now))
}

func (grant *AccessGrant) ValidatePolicyGrant() error {
	if grant == nil {
		return errors.New("access grant is required")
	}
	grant.PersonID = strings.TrimSpace(grant.PersonID)
	grant.PublicationID = strings.TrimSpace(grant.PublicationID)
	grant.SourceReference = strings.TrimSpace(grant.SourceReference)
	grant.PolicyKey = strings.TrimSpace(grant.PolicyKey)
	grant.CreatedBy = strings.TrimSpace(grant.CreatedBy)
	grant.Reason = strings.TrimSpace(grant.Reason)
	if grant.PersonID == "" || grant.SourceReference == "" || len(grant.SourceReference) > 200 || grant.CreatedBy == "" || grant.Reason == "" || grant.StartsAt.IsZero() {
		return errors.New("person, source reference, actor, reason, and start time are required")
	}
	if grant.EndsAt != nil && !grant.EndsAt.After(grant.StartsAt) {
		return errors.New("access expiry must be after its start time")
	}
	if grant.Benefit == BenefitMembership {
		if grant.PublicationID != "" {
			return errors.New("membership access cannot name an article")
		}
	} else if grant.Benefit == BenefitArticle {
		if grant.PublicationID == "" {
			return errors.New("article access requires a publication ID")
		}
	} else {
		return errors.New("access benefit must be membership or article")
	}
	validPolicy := false
	switch grant.SourceKind {
	case AccessSourceManual:
		validPolicy = grant.PolicyKey == AccessPolicyComplimentary
	case AccessSourcePromotion:
		validPolicy = grant.PolicyKey == AccessPolicyTrial && grant.Benefit == BenefitMembership && grant.EndsAt != nil
	case AccessSourceLegacyImport:
		validPolicy = grant.PolicyKey == AccessPolicySubstackImport && grant.Benefit == BenefitMembership && grant.EndsAt != nil
	case AccessSourceBTCPPBenefit:
		validPolicy = grant.Benefit == BenefitMembership && (grant.PolicyKey == AccessPolicyTicketBundle || grant.PolicyKey == AccessPolicyContributor)
	case AccessSourceCommerce:
		return ErrCommerceGrant
	}
	if !validPolicy {
		return errors.New("access source, policy, and benefit do not form an approved grant type")
	}
	return nil
}

func cloneAccessGrant(grant *AccessGrant) *AccessGrant {
	if grant == nil {
		return nil
	}
	copy := *grant
	if grant.EndsAt != nil {
		value := *grant.EndsAt
		copy.EndsAt = &value
	}
	if grant.RevokedAt != nil {
		value := *grant.RevokedAt
		copy.RevokedAt = &value
	}
	return &copy
}

func samePolicyAccessGrant(left, right *AccessGrant) bool {
	return left != nil && right != nil && left.PersonID == right.PersonID && left.Benefit == right.Benefit &&
		left.PublicationID == right.PublicationID && left.SourceKind == right.SourceKind && left.SourceReference == right.SourceReference &&
		left.PolicyKey == right.PolicyKey && left.StartsAt.Equal(right.StartsAt) && equalOptionalTime(left.EndsAt, right.EndsAt) &&
		left.CreatedBy == right.CreatedBy && left.Reason == right.Reason
}

func equalOptionalTime(left, right *time.Time) bool {
	return left == nil && right == nil || left != nil && right != nil && left.Equal(*right)
}

func (s *MemoryStore) CreatePolicyAccessGrant(_ context.Context, grant *AccessGrant) (bool, error) {
	if err := grant.ValidatePolicyGrant(); err != nil {
		return false, err
	}
	copy := cloneAccessGrant(grant)
	copy.StartsAt = copy.StartsAt.UTC()
	if copy.EndsAt != nil {
		value := copy.EndsAt.UTC()
		copy.EndsAt = &value
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if copy.Benefit == BenefitArticle && s.publications[copy.PublicationID] == nil {
		return false, ErrNotFound
	}
	for _, existing := range s.accessGrants {
		if existing.SourceKind != copy.SourceKind || existing.SourceReference != copy.SourceReference {
			continue
		}
		if !samePolicyAccessGrant(existing, copy) {
			return false, ErrAccessGrantConflict
		}
		grant.ID, grant.CreatedAt = existing.ID, existing.CreatedAt
		return false, nil
	}
	copy.ID = randomUUID()
	copy.CreatedAt = time.Now().UTC()
	s.accessGrants[copy.ID] = copy
	grant.ID, grant.CreatedAt = copy.ID, copy.CreatedAt
	return true, nil
}

func (s *MemoryStore) ListAccessGrants(_ context.Context, maximum int) ([]*AccessGrant, error) {
	if maximum <= 0 || maximum > 500 {
		maximum = 200
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	grants := make([]*AccessGrant, 0, len(s.accessGrants))
	for _, grant := range s.accessGrants {
		grants = append(grants, cloneAccessGrant(grant))
	}
	sort.Slice(grants, func(i, j int) bool { return grants[i].CreatedAt.After(grants[j].CreatedAt) })
	if len(grants) > maximum {
		grants = grants[:maximum]
	}
	return grants, nil
}

func (s *MemoryStore) RevokePolicyAccessGrant(_ context.Context, id, actor, reason string, at time.Time) (bool, error) {
	id, actor, reason = strings.TrimSpace(id), strings.TrimSpace(actor), strings.TrimSpace(reason)
	if id == "" || actor == "" || reason == "" || at.IsZero() {
		return false, errors.New("grant, actor, reason, and revocation time are required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	grant := s.accessGrants[id]
	if grant == nil {
		return false, ErrNotFound
	}
	if grant.SourceKind == AccessSourceCommerce {
		return false, ErrCommerceGrant
	}
	if grant.RevokedAt != nil {
		return false, nil
	}
	value := at.UTC()
	grant.RevokedAt, grant.RevokedBy, grant.RevocationReason = &value, actor, reason
	return true, nil
}

func (s *MemoryStore) HasPaidAccess(_ context.Context, personID, publicationID string, now time.Time) (bool, error) {
	personID, publicationID = strings.TrimSpace(personID), strings.TrimSpace(publicationID)
	if personID == "" || publicationID == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if closureEffective(s.serviceClosure, now) {
		return false, nil
	}
	if _, deleted := s.accountDeletions[personID]; deleted {
		return false, nil
	}
	for _, grant := range s.accessGrants {
		if grant.PersonID == personID && grant.activeAt(now) && (grant.Benefit == BenefitMembership || grant.Benefit == BenefitArticle && grant.PublicationID == publicationID) {
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryStore) HasMembershipAccess(_ context.Context, personID string, now time.Time) (bool, error) {
	personID = strings.TrimSpace(personID)
	if personID == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if closureEffective(s.serviceClosure, now) {
		return false, nil
	}
	if _, deleted := s.accountDeletions[personID]; deleted {
		return false, nil
	}
	for _, grant := range s.accessGrants {
		if grant.PersonID == personID && grant.Benefit == BenefitMembership && grant.activeAt(now) {
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryStore) applyAccessGrantLocked(event OpenAccessContributionEvent) error {
	if event.AccessAction == "retain" || (!event.Source.membership() && event.Source != OpenAccessArticleUnlock) {
		return nil
	}
	for _, grant := range s.accessGrants {
		if grant.SourceKind != AccessSourceCommerce || grant.SourceReference != event.SourceReference {
			continue
		}
		if event.Kind == OpenAccessSettled {
			if grant.PersonID != event.PersonID {
				return ErrOpenAccessConflict
			}
			return nil
		}
		if grant.RevokedAt == nil {
			revokedAt := event.OccurredAt
			grant.RevokedAt = &revokedAt
			grant.RevokedBy = "commerce"
			grant.RevocationReason = "commerce reversal " + event.EventID
		}
		return nil
	}
	if event.Kind == OpenAccessReversed {
		return errors.New("reversal has no matching access grant")
	}
	grant := &AccessGrant{
		ID: randomUUID(), PersonID: event.PersonID, SourceKind: AccessSourceCommerce, SourceReference: event.SourceReference,
		StartsAt: event.OccurredAt, CreatedAt: time.Now().UTC(),
	}
	if event.Source.membership() {
		grant.Benefit = BenefitMembership
		grant.PolicyKey = AccessPolicyPaidMembership
		grant.StartsAt = event.AccessStartsAt
		endsAt := event.AccessEndsAt
		grant.EndsAt = &endsAt
	} else {
		grant.Benefit = BenefitArticle
		grant.PublicationID = event.PublicationID
		grant.PolicyKey = AccessPolicyArticlePurchase
	}
	s.accessGrants[grant.ID] = grant
	return nil
}

func (store *PostgresStore) CreatePolicyAccessGrant(ctx context.Context, grant *AccessGrant) (bool, error) {
	if err := grant.ValidatePolicyGrant(); err != nil {
		return false, err
	}
	grant.StartsAt = grant.StartsAt.UTC()
	if grant.EndsAt != nil {
		value := grant.EndsAt.UTC()
		grant.EndsAt = &value
	}
	row := store.pool.QueryRow(ctx, `
		INSERT INTO insider_access_grants(
		  person_id,benefit,publication_id,source_kind,source_reference,policy_key,starts_at,ends_at,created_by,reason
		) VALUES($1,$2,NULLIF($3,'')::uuid,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT(source_kind,source_reference) DO NOTHING
		RETURNING id::text,created_at
	`, grant.PersonID, grant.Benefit, grant.PublicationID, grant.SourceKind, grant.SourceReference,
		grant.PolicyKey, grant.StartsAt, grant.EndsAt, grant.CreatedBy, grant.Reason)
	if err := row.Scan(&grant.ID, &grant.CreatedAt); err == nil {
		return true, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	existing, err := store.accessGrantBySource(ctx, grant.SourceKind, grant.SourceReference)
	if err != nil {
		return false, err
	}
	if !samePolicyAccessGrant(existing, grant) {
		return false, ErrAccessGrantConflict
	}
	grant.ID, grant.CreatedAt = existing.ID, existing.CreatedAt
	return false, nil
}

const accessGrantSelect = `SELECT id::text,person_id,benefit,coalesce(publication_id::text,''),source_kind,
	source_reference,policy_key,starts_at,ends_at,created_by,reason,created_at,revoked_at,revoked_by,revocation_reason
	FROM insider_access_grants`

func scanAccessGrant(row pgx.Row) (*AccessGrant, error) {
	grant := new(AccessGrant)
	err := row.Scan(&grant.ID, &grant.PersonID, &grant.Benefit, &grant.PublicationID, &grant.SourceKind,
		&grant.SourceReference, &grant.PolicyKey, &grant.StartsAt, &grant.EndsAt, &grant.CreatedBy,
		&grant.Reason, &grant.CreatedAt, &grant.RevokedAt, &grant.RevokedBy, &grant.RevocationReason)
	return grant, err
}

func (store *PostgresStore) accessGrantBySource(ctx context.Context, source AccessSourceKind, reference string) (*AccessGrant, error) {
	grant, err := scanAccessGrant(store.pool.QueryRow(ctx, accessGrantSelect+` WHERE source_kind=$1 AND source_reference=$2`, source, reference))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return grant, err
}

func (store *PostgresStore) ListAccessGrants(ctx context.Context, maximum int) ([]*AccessGrant, error) {
	if maximum <= 0 || maximum > 500 {
		maximum = 200
	}
	rows, err := store.pool.Query(ctx, accessGrantSelect+` ORDER BY created_at DESC,id DESC LIMIT $1`, maximum)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []*AccessGrant
	for rows.Next() {
		grant := new(AccessGrant)
		if err := rows.Scan(&grant.ID, &grant.PersonID, &grant.Benefit, &grant.PublicationID, &grant.SourceKind,
			&grant.SourceReference, &grant.PolicyKey, &grant.StartsAt, &grant.EndsAt, &grant.CreatedBy,
			&grant.Reason, &grant.CreatedAt, &grant.RevokedAt, &grant.RevokedBy, &grant.RevocationReason); err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	return grants, rows.Err()
}

func (store *PostgresStore) RevokePolicyAccessGrant(ctx context.Context, id, actor, reason string, at time.Time) (bool, error) {
	id, actor, reason = strings.TrimSpace(id), strings.TrimSpace(actor), strings.TrimSpace(reason)
	if id == "" || actor == "" || reason == "" || at.IsZero() {
		return false, errors.New("grant, actor, reason, and revocation time are required")
	}
	command, err := store.pool.Exec(ctx, `
		UPDATE insider_access_grants SET revoked_at=$2,revoked_by=$3,revocation_reason=$4
		WHERE id=$1::uuid AND source_kind <> 'commerce' AND revoked_at IS NULL
	`, id, at.UTC(), actor, reason)
	if err != nil {
		return false, err
	}
	if command.RowsAffected() == 1 {
		return true, nil
	}
	var source AccessSourceKind
	var revokedAt *time.Time
	if err := store.pool.QueryRow(ctx, `SELECT source_kind,revoked_at FROM insider_access_grants WHERE id=$1::uuid`, id).Scan(&source, &revokedAt); errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	} else if err != nil {
		return false, err
	}
	if source == AccessSourceCommerce {
		return false, ErrCommerceGrant
	}
	return false, nil
}

func (store *PostgresStore) HasPaidAccess(ctx context.Context, personID, publicationID string, now time.Time) (bool, error) {
	if strings.TrimSpace(personID) == "" || strings.TrimSpace(publicationID) == "" {
		return false, nil
	}
	var allowed bool
	err := store.pool.QueryRow(ctx, `
		SELECT EXISTS(
		  SELECT 1 FROM insider_access_grants
		  WHERE NOT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1) AND person_id=$1 AND revoked_at IS NULL AND starts_at <= $3
		    AND (ends_at IS NULL OR ends_at > $3)
 AND NOT EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at <= $3)
		    AND (benefit='membership' OR (benefit='article' AND publication_id=$2::uuid))
		)
	`, personID, publicationID, now).Scan(&allowed)
	return allowed, err
}

func (store *PostgresStore) HasMembershipAccess(ctx context.Context, personID string, now time.Time) (bool, error) {
	if strings.TrimSpace(personID) == "" {
		return false, nil
	}
	var allowed bool
	err := store.pool.QueryRow(ctx, `
		SELECT EXISTS(
		  SELECT 1 FROM insider_access_grants
		  WHERE NOT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1) AND person_id=$1 AND benefit='membership' AND revoked_at IS NULL AND starts_at <= $2
		    AND (ends_at IS NULL OR ends_at > $2)
 AND NOT EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at <= $2)
		)
	`, personID, now).Scan(&allowed)
	return allowed, err
}

func applyPostgresAccessGrant(ctx context.Context, tx pgx.Tx, event OpenAccessContributionEvent) error {
	if event.AccessAction == "retain" || (!event.Source.membership() && event.Source != OpenAccessArticleUnlock) {
		return nil
	}
	if event.Kind == OpenAccessReversed {
		command, err := tx.Exec(ctx, `
			UPDATE insider_access_grants SET revoked_at=$2,revoked_by='commerce',revocation_reason=$3
			WHERE source_kind='commerce' AND source_reference=$1 AND revoked_at IS NULL
		`, event.SourceReference, event.OccurredAt, "commerce reversal "+event.EventID)
		if err != nil {
			return err
		}
		if command.RowsAffected() == 0 {
			// Another reviewed partial refund may already have revoked this
			// grant. Keep its original audit facts intact.
			var revoked bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_access_grants WHERE source_kind='commerce' AND source_reference=$1 AND person_id=$2 AND revoked_at IS NOT NULL)`, event.SourceReference, event.PersonID).Scan(&revoked); err != nil {
				return err
			}
			if !revoked {
				return errors.New("reversal has no matching access grant")
			}
		}
		return nil
	}
	benefit, policyKey, publicationID := BenefitArticle, AccessPolicyArticlePurchase, event.PublicationID
	startsAt, endsAt := event.OccurredAt, (*time.Time)(nil)
	if event.Source.membership() {
		benefit, policyKey, publicationID = BenefitMembership, AccessPolicyPaidMembership, ""
		startsAt, endsAt = event.AccessStartsAt, &event.AccessEndsAt
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO insider_access_grants(
		  person_id,benefit,publication_id,source_kind,source_reference,policy_key,starts_at,ends_at
		) VALUES($1,$2,NULLIF($3,'')::uuid,'commerce',$4,$5,$6,$7)
		ON CONFLICT(source_kind,source_reference) DO NOTHING
	`, event.PersonID, benefit, publicationID, event.SourceReference, policyKey, startsAt, endsAt)
	return err
}
