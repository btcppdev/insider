package insider

import (
	"context"
	"time"
)

const MonthlyMemberGiftReads = 21
const AccessPolicyMemberGift = "member_gift"

// The allowance is shared across all articles and resets each calendar month
// in UTC. It is computed from immutable claims, never from link creation.
type MemberGiftAllowance struct {
	Eligible               bool
	Limit, Used, Remaining int
	PeriodStart, ResetsAt  time.Time
}

func memberGiftPeriod(now time.Time) MemberGiftAllowance {
	now = now.UTC()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return MemberGiftAllowance{Limit: MonthlyMemberGiftReads, PeriodStart: start, ResetsAt: start.AddDate(0, 1, 0)}
}

type memberGiftClaim struct {
	LinkID, OwnerID, PersonID, GrantID string
	ClaimedAt                          time.Time
}

func paidGiftMembership(grant *AccessGrant, now time.Time) bool {
	return grant.activeAt(now) && grant.Benefit == BenefitMembership &&
		((grant.SourceKind == AccessSourceCommerce && grant.PolicyKey == AccessPolicyPaidMembership) ||
			(grant.SourceKind == AccessSourceLegacyImport && grant.PolicyKey == AccessPolicySubstackImport))
}

func (s *MemoryStore) memberGiftAllowanceLocked(personID string, now time.Time) MemberGiftAllowance {
	a := memberGiftPeriod(now)
	for _, claim := range s.memberGiftClaims {
		if claim.OwnerID == personID && !claim.ClaimedAt.Before(a.PeriodStart) && claim.ClaimedAt.Before(a.ResetsAt) {
			a.Used++
		}
	}
	if _, deleted := s.accountDeletions[personID]; deleted || closureEffective(s.serviceClosure, now) {
		return a
	}
	for _, grant := range s.accessGrants {
		if grant.PersonID == personID && paidGiftMembership(grant, now) {
			a.Eligible = true
			a.Remaining = max(0, a.Limit-a.Used)
			break
		}
	}
	return a
}

func (s *MemoryStore) MemberGiftAllowance(_ context.Context, personID string, now time.Time) (MemberGiftAllowance, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.memberGiftAllowanceLocked(personID, now), nil
}

func (s *MemoryStore) decorateMemberGiftLocked(link *GiftLink) {
	a := s.memberGiftAllowanceLocked(link.PersonID, time.Now().UTC())
	link.MemberRemaining = a.Remaining
	for _, claim := range s.memberGiftClaims {
		if claim.LinkID == link.ID {
			link.MemberClaimed++
		}
	}
}

func memberGiftAccessGrant(publicationID, personID, ownerID string, at time.Time) *AccessGrant {
	return &AccessGrant{ID: randomUUID(), PersonID: personID, Benefit: BenefitArticle, PublicationID: publicationID,
		SourceKind: AccessSourceBTCPPBenefit, SourceReference: "member-gift:" + randomUUID(), PolicyKey: AccessPolicyMemberGift,
		CreatedBy: ownerID, Reason: "Monthly membership gift read", StartsAt: at, CreatedAt: at}
}

// Purchased inventory stays separate for refunds, reporting, and top-ups.
func (link *GiftLink) Available() int    { return link.Remaining + link.MemberRemaining }
func (link *GiftLink) TotalClaimed() int { return link.Claimed + link.MemberClaimed }
