package insider

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const giftReadsProduct = "insider.article.gifts"
const MaxGiftReads = 1000

var ErrGiftExhausted = errors.New("all gift reads have been claimed")
var ErrGiftUnavailable = errors.New("gift access is unavailable")

func validUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	_, err := hex.DecodeString(strings.ReplaceAll(value, "-", ""))
	return err == nil
}

type GiftLink struct {
	ID, PublicationID, PersonID    string
	Title, Slug                    string
	Purchased, Claimed, Remaining  int
	MemberRemaining, MemberClaimed int
	CreatedAt                      time.Time
	URL                            string
}

// Payment facts come only from authenticated commerce fulfillment. Quantity
// counts recipients; IncludeBuyer is an additional, separately priced unlock.
type GiftPurchaseEvent struct {
	EventID, LinkID, PublicationID, PersonID, SourceReference string
	ContributionPublicationID                                 string
	Kind                                                      OpenAccessEventKind
	Quantity                                                  int
	IncludeBuyer                                              bool
	AmountCents                                               int64
	ReversesEventID, AccessAction                             string
	OccurredAt                                                time.Time
}

type giftClaim struct {
	LinkID, PersonID, SettlementID, GrantID string
}

func giftPrice(quantity int, includeBuyer bool) (int64, error) {
	if quantity < 1 || quantity > MaxGiftReads {
		return 0, errors.New("choose between 1 and 1,000 gift reads")
	}
	reads := quantity
	if includeBuyer {
		reads++
	}
	return int64(reads) * DefaultArticleUnlockCents, nil
}

func (event GiftPurchaseEvent) Validate() error {
	amount, err := giftPrice(event.Quantity, event.IncludeBuyer)
	if err != nil {
		return err
	}
	if event.ContributionPublicationID != "" && event.ContributionPublicationID != event.PublicationID {
		return errors.New("gift funding must match its article")
	}
	if event.AmountCents != amount || event.OccurredAt.IsZero() || !validUUID(event.LinkID) || event.PublicationID == "" ||
		strings.TrimSpace(event.PersonID) == "" || strings.TrimSpace(event.EventID) == "" || len(event.EventID) > 180 ||
		strings.TrimSpace(event.SourceReference) == "" || len(event.SourceReference) > 160 {
		return errors.New("invalid gift purchase")
	}
	if event.Kind == OpenAccessSettled && event.ReversesEventID == "" && event.AccessAction == "" {
		return nil
	}
	if event.Kind == OpenAccessReversed && event.ReversesEventID != "" && (event.AccessAction == "retain" || event.AccessAction == "revoke") {
		return nil
	}
	return errors.New("invalid gift settlement or refund")
}

func sameGiftEvent(a, b GiftPurchaseEvent) bool {
	at, bt := a.OccurredAt, b.OccurredAt
	a.OccurredAt, b.OccurredAt = time.Time{}, time.Time{}
	return a == b && at.Equal(bt)
}

func validateGiftEvent(event GiftPurchaseEvent, link *GiftLink, events map[string]GiftPurchaseEvent) error {
	if link == nil || link.PersonID != event.PersonID || link.PublicationID != event.PublicationID {
		return ErrNotFound
	}
	if event.Kind == OpenAccessSettled {
		for _, prior := range events {
			if prior.Kind == OpenAccessSettled && prior.SourceReference == event.SourceReference {
				return ErrOpenAccessConflict
			}
		}
		return nil
	}
	original, exists := events[event.ReversesEventID]
	if !exists || original.Kind != OpenAccessSettled || original.LinkID != event.LinkID || original.PublicationID != event.PublicationID ||
		original.PersonID != event.PersonID || original.SourceReference != event.SourceReference || original.Quantity != event.Quantity ||
		original.IncludeBuyer != event.IncludeBuyer || original.AmountCents != event.AmountCents || original.ContributionPublicationID != event.ContributionPublicationID {
		return errors.New("gift refund does not match its settlement")
	}
	return nil
}

func giftInventory(link *GiftLink, events map[string]GiftPurchaseEvent, claims []giftClaim) (*GiftLink, []GiftPurchaseEvent) {
	result := *link
	result.Purchased, result.Claimed, result.Remaining = 0, 0, 0
	refunded := make(map[string]bool)
	used := make(map[string]int)
	for _, event := range events {
		if event.Kind == OpenAccessReversed {
			refunded[event.ReversesEventID] = true
		}
	}
	for _, claim := range claims {
		if claim.LinkID == link.ID {
			used[claim.SettlementID]++
			result.Claimed++
		}
	}
	var available []GiftPurchaseEvent
	for _, event := range events {
		if event.Kind != OpenAccessSettled || event.LinkID != link.ID {
			continue
		}
		result.Purchased += event.Quantity
		if !refunded[event.EventID] && used[event.EventID] < event.Quantity {
			result.Remaining += event.Quantity - used[event.EventID]
			available = append(available, event)
		}
	}
	sort.Slice(available, func(i, j int) bool {
		if available[i].OccurredAt.Equal(available[j].OccurredAt) {
			return available[i].EventID < available[j].EventID
		}
		return available[i].OccurredAt.Before(available[j].OccurredAt)
	})
	return &result, available
}

func (s *MemoryStore) EnsureGiftLink(_ context.Context, publicationID, personID string) (*GiftLink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	publication := s.publications[publicationID]
	if publication == nil || strings.TrimSpace(personID) == "" {
		return nil, ErrNotFound
	}
	for _, link := range s.giftLinks {
		if link.PersonID == personID && link.PublicationID == publicationID {
			result, _ := giftInventory(link, s.giftEvents, s.giftClaims)
			s.decorateMemberGiftLocked(result)
			return result, nil
		}
	}
	link := &GiftLink{ID: randomUUID(), PublicationID: publicationID, PersonID: personID, CreatedAt: time.Now().UTC()}
	s.giftLinks[link.ID] = link
	result := *link
	s.decorateMemberGiftLocked(&result)
	return &result, nil
}

func (s *MemoryStore) GiftLink(_ context.Context, id string) (*GiftLink, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	link := s.giftLinks[id]
	if link == nil {
		return nil, ErrNotFound
	}
	result, _ := giftInventory(link, s.giftEvents, s.giftClaims)
	s.decorateMemberGiftLocked(result)
	if publication := s.publications[link.PublicationID]; publication != nil {
		result.Title, result.Slug = publication.Title, publication.Slug
	}
	return result, nil
}

func (s *MemoryStore) GiftLinksByPerson(_ context.Context, personID string) ([]*GiftLink, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var links []*GiftLink
	for _, link := range s.giftLinks {
		if link.PersonID != personID {
			continue
		}
		result, _ := giftInventory(link, s.giftEvents, s.giftClaims)
		s.decorateMemberGiftLocked(result)
		if publication := s.publications[link.PublicationID]; publication != nil {
			result.Title, result.Slug = publication.Title, publication.Slug
		}
		links = append(links, result)
	}
	sort.Slice(links, func(i, j int) bool { return links[i].CreatedAt.After(links[j].CreatedAt) })
	return links, nil
}

func (s *MemoryStore) ApplyGiftPurchaseEvent(_ context.Context, event GiftPurchaseEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if prior, exists := s.giftEvents[event.EventID]; exists {
		if !sameGiftEvent(prior, event) {
			return ErrOpenAccessConflict
		}
		return nil
	}
	if err := validateGiftEvent(event, s.giftLinks[event.LinkID], s.giftEvents); err != nil {
		return err
	}
	if event.Kind == OpenAccessSettled && event.IncludeBuyer {
		grant := giftAccessGrant(event.PublicationID, event.PersonID, event.SourceReference+":buyer", event.OccurredAt)
		s.accessGrants[grant.ID] = grant
	}
	if event.Kind == OpenAccessReversed && event.AccessAction == "revoke" {
		for _, claim := range s.giftClaims {
			if claim.SettlementID == event.ReversesEventID {
				revokeGiftGrant(s.accessGrants[claim.GrantID], event)
			}
		}
		for _, grant := range s.accessGrants {
			if grant.SourceKind == AccessSourceCommerce && grant.SourceReference == event.SourceReference+":buyer" {
				revokeGiftGrant(grant, event)
			}
		}
	}
	s.giftEvents[event.EventID] = event
	return nil
}

func giftAccessGrant(publicationID, personID, reference string, at time.Time) *AccessGrant {
	return &AccessGrant{ID: randomUUID(), PersonID: personID, Benefit: BenefitArticle, PublicationID: publicationID,
		SourceKind: AccessSourceCommerce, SourceReference: reference, PolicyKey: AccessPolicyArticlePurchase, StartsAt: at, CreatedAt: at}
}

func revokeGiftGrant(grant *AccessGrant, event GiftPurchaseEvent) {
	if grant != nil && grant.RevokedAt == nil {
		at := event.OccurredAt
		grant.RevokedAt, grant.RevokedBy, grant.RevocationReason = &at, "commerce", "gift purchase reversal "+event.EventID
	}
}

func (s *MemoryStore) ClaimGiftRead(_ context.Context, linkID, personID string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A competing request may have granted access while this one waited. Use
	// the time after locking so that new grant is already effective here.
	if current := time.Now().UTC(); current.After(now) {
		now = current
	}
	link := s.giftLinks[linkID]
	if link == nil || strings.TrimSpace(personID) == "" {
		return false, ErrNotFound
	}
	publication := s.publications[link.PublicationID]
	if publication == nil || publication.Status != StatusPublished || closureEffective(s.serviceClosure, now) {
		return false, ErrGiftUnavailable
	}
	if _, deleted := s.accountDeletions[personID]; deleted {
		return false, ErrGiftUnavailable
	}
	if publication.EffectiveAccess(now) == AccessPublic {
		return false, nil
	}
	for _, grant := range s.accessGrants {
		if grant.PersonID == personID && grant.activeAt(now) && (grant.Benefit == BenefitMembership || grant.Benefit == BenefitArticle && grant.PublicationID == publication.ID) {
			return false, nil
		}
	}
	allowance := s.memberGiftAllowanceLocked(link.PersonID, now)
	if allowance.Remaining > 0 && link.PersonID != personID {
		grant := memberGiftAccessGrant(publication.ID, personID, link.PersonID, now)
		s.accessGrants[grant.ID] = grant
		s.memberGiftClaims = append(s.memberGiftClaims, memberGiftClaim{LinkID: linkID, OwnerID: link.PersonID, PersonID: personID, GrantID: grant.ID, ClaimedAt: now})
		return true, nil
	}
	_, available := giftInventory(link, s.giftEvents, s.giftClaims)
	if len(available) == 0 {
		return false, ErrGiftExhausted
	}
	grant := giftAccessGrant(publication.ID, personID, "gift:"+randomUUID(), now)
	s.accessGrants[grant.ID] = grant
	s.giftClaims = append(s.giftClaims, giftClaim{LinkID: linkID, PersonID: personID, SettlementID: available[0].EventID, GrantID: grant.ID})
	return true, nil
}

func giftDescription(quantity int, includeBuyer bool) string {
	if includeBuyer {
		return fmt.Sprintf("bitcoin++ Insider article access + %d gift reads", quantity)
	}
	return fmt.Sprintf("bitcoin++ Insider · %d gift reads", quantity)
}
