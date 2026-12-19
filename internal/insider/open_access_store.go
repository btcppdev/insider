package insider

import (
	"context"
	"errors"
	"sort"
	"time"
)

func (s *MemoryStore) OpenAccessCampaign(_ context.Context, publicationID string) (*OpenAccessCampaign, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	campaign, ok := s.openAccessCampaigns[publicationID]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneOpenAccessCampaign(campaign), nil
}

func (s *MemoryStore) ConfigureOpenAccessCampaign(_ context.Context, publicationID string, campaign *OpenAccessCampaign) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	publication, ok := s.publications[publicationID]
	if !ok {
		return ErrNotFound
	}
	existing := s.openAccessCampaigns[publicationID]
	hasEvents := false
	for _, event := range s.openAccessEvents {
		if event.PublicationID == publicationID {
			hasEvents = true
			break
		}
	}
	if campaign == nil {
		if existing != nil && (hasEvents || existing.FundedCents > 0 || existing.State == OpenAccessUnlocked) {
			return ErrOpenAccessLocked
		}
		delete(s.openAccessCampaigns, publicationID)
		return nil
	}
	configured := cloneOpenAccessCampaign(campaign)
	configured.PublicationID = publicationID
	configured.State = OpenAccessFunding
	configured.FundedCents = 0
	configured.ContributorCount = 0
	configured.NamedContributors = nil
	configured.AnonymousContributorCount = 0
	configured.UnlockedAt = nil
	if err := configured.Validate(); err != nil {
		return err
	}
	if publication.Access != AccessMembers || publication.PublicAt != nil {
		return errors.New("open access funding requires a member-only publication without a scheduled public release")
	}
	if existing != nil && (hasEvents || existing.FundedCents > 0 || existing.State == OpenAccessUnlocked) {
		if existing.TargetCents == configured.TargetCents && existing.ArticlePriceCents == configured.ArticlePriceCents && existing.ProductionCostCents == configured.ProductionCostCents {
			return nil
		}
		return ErrOpenAccessLocked
	}
	now := time.Now().UTC()
	configured.CreatedAt = now
	if existing != nil {
		configured.CreatedAt = existing.CreatedAt
	}
	configured.UpdatedAt = now
	s.openAccessCampaigns[publicationID] = configured
	return nil
}

func (s *MemoryStore) ApplyOpenAccessEvent(_ context.Context, event OpenAccessContributionEvent) (*OpenAccessCampaign, bool, error) {
	if err := event.Validate(); err != nil {
		return nil, false, err
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	event = cloneOpenAccessEvent(event)
	redactCredit(event.PublicCredit, s.accountDeletions)
	campaign, ok := s.openAccessCampaigns[event.PublicationID]
	if !ok {
		return nil, false, ErrNotFound
	}
	if existing, ok := s.openAccessEvents[event.EventID]; ok {
		if !sameOpenAccessEvent(existing, event) {
			return nil, false, ErrOpenAccessConflict
		}
		return cloneOpenAccessCampaign(campaign), false, nil
	}
	publication := s.publications[event.PublicationID]
	if publication == nil {
		return nil, false, ErrNotFound
	}
	if err := validateOpenAccessEventAgainstCampaign(event, campaign, publication, mapOpenAccessEvents(s.openAccessEvents)); err != nil {
		return nil, false, err
	}
	if err := s.applyAccessGrantLocked(event); err != nil {
		return nil, false, err
	}
	s.openAccessEvents[event.EventID] = cloneOpenAccessEvent(event)
	events := eventsForPublication(s.openAccessEvents, event.PublicationID)
	funded, contributors, named, anonymous := openAccessTotals(events)
	campaign.FundedCents = funded
	campaign.UpdatedAt = time.Now().UTC()
	unlocked := false
	if campaign.State == OpenAccessFunding {
		campaign.ContributorCount = contributors
		campaign.NamedContributors = named
		campaign.AnonymousContributorCount = anonymous
		if funded >= campaign.TargetCents {
			unlocked = true
			campaign.State = OpenAccessUnlocked
			unlockedAt := campaign.UpdatedAt
			campaign.UnlockedAt = &unlockedAt
			publication.Access = AccessPublic
			publication.PublicAt = nil
			publication.PublicAccessCredit = nil
			publication.PublicAccessCredits = append([]PublicAccessCredit(nil), named...)
			publication.PublicAccessContributorCount = contributors
			publication.UpdatedAt = campaign.UpdatedAt
			redactPublicationAttribution(publication, s.accountDeletions)
			s.publications[publication.ID] = clonePublication(publication)
		}
	} else if event.Kind == OpenAccessSettled {
		// A settlement that was already in flight when another payment crossed
		// the target is still valid. Preserve it in the ledger and extend the
		// frozen public contributor roll without ever re-locking the article.
		contributors, named, anonymous = openAccessHistoricalContributors(events)
		campaign.ContributorCount = contributors
		campaign.NamedContributors = named
		campaign.AnonymousContributorCount = anonymous
		publication.PublicAccessCredits = append([]PublicAccessCredit(nil), named...)
		publication.PublicAccessContributorCount = contributors
		publication.UpdatedAt = campaign.UpdatedAt
		redactPublicationAttribution(publication, s.accountDeletions)
		s.publications[publication.ID] = clonePublication(publication)
	}
	for i := range campaign.NamedContributors {
		redactCredit(&campaign.NamedContributors[i], s.accountDeletions)
	}
	return cloneOpenAccessCampaign(campaign), unlocked, nil
}

func validateOpenAccessEventAgainstCampaign(event OpenAccessContributionEvent, campaign *OpenAccessCampaign, publication *Publication, events map[string]OpenAccessContributionEvent) error {
	if event.Kind == OpenAccessSettled {
		expectedAccess := AccessMembers
		if campaign.State == OpenAccessUnlocked {
			expectedAccess = AccessPublic
		}
		if publication.Status != StatusPublished || publication.EffectiveAccess(time.Now().UTC()) != expectedAccess {
			return ErrOpenAccessLocked
		}
		switch event.Source {
		case OpenAccessAnnualMembership:
			if event.AmountCents != AnnualMembershipCents {
				return errors.New("annual membership contribution must be $210")
			}
		case OpenAccessMonthlyMembership:
			if event.AmountCents != MonthlyMembershipCents {
				return errors.New("monthly membership contribution must be $21")
			}
		case OpenAccessArticleUnlock:
			if event.AmountCents != campaign.ArticlePriceCents {
				return errors.New("article contribution does not match its frozen unlock price")
			}
		}
		for _, existing := range events {
			if existing.Kind == OpenAccessSettled && existing.SourceReference == event.SourceReference {
				return ErrOpenAccessConflict
			}
		}
		return nil
	}
	original, ok := events[event.ReversesEventID]
	if !ok || original.Kind != OpenAccessSettled || original.PublicationID != event.PublicationID || original.Source != event.Source || original.SourceReference != event.SourceReference || original.PersonID != event.PersonID {
		return errors.New("open access reversal does not match a settled contribution")
	}
	reversed := int64(0)
	for _, existing := range events {
		if existing.Kind == OpenAccessReversed && existing.ReversesEventID == original.EventID {
			reversed += existing.AmountCents
		}
	}
	if reversed+event.AmountCents > original.AmountCents {
		return errors.New("open access reversal exceeds the settled contribution")
	}
	return nil
}

func openAccessTotals(events []OpenAccessContributionEvent) (int64, int, []PublicAccessCredit, int) {
	settlements := make([]OpenAccessContributionEvent, 0, len(events))
	reversed := make(map[string]int64)
	for _, event := range events {
		if event.Kind == OpenAccessSettled {
			settlements = append(settlements, event)
		} else {
			reversed[event.ReversesEventID] += event.AmountCents
		}
	}
	sort.SliceStable(settlements, func(i, j int) bool {
		if settlements[i].OccurredAt.Equal(settlements[j].OccurredAt) {
			return settlements[i].EventID < settlements[j].EventID
		}
		return settlements[i].OccurredAt.Before(settlements[j].OccurredAt)
	})
	funded := int64(0)
	activePeople := make(map[string]bool)
	credits := make(map[string]PublicAccessCredit)
	for _, event := range settlements {
		amount := event.AmountCents - reversed[event.EventID]
		if amount <= 0 {
			continue
		}
		funded += amount
		contributor := event.PersonID
		if contributor == "" {
			contributor = "anonymous-tip:" + event.SourceReference
		}
		activePeople[contributor] = true
		if event.PublicCredit != nil {
			if _, recorded := credits[event.PersonID]; !recorded {
				credits[event.PersonID] = *event.PublicCredit
			}
		}
	}
	named := make([]PublicAccessCredit, 0, len(credits))
	for personID, credit := range credits {
		if activePeople[personID] {
			named = append(named, credit)
		}
	}
	sort.Slice(named, func(i, j int) bool {
		if named[i].Name == named[j].Name {
			return named[i].PersonID < named[j].PersonID
		}
		return named[i].Name < named[j].Name
	})
	contributors := len(activePeople)
	return funded, contributors, named, contributors - len(named)
}

// openAccessHistoricalContributors keeps the public roll frozen after release,
// even if a later refund reduces the active funding total. Settlements already
// in flight may still add a contributor, but a reversal never removes one.
func openAccessHistoricalContributors(events []OpenAccessContributionEvent) (int, []PublicAccessCredit, int) {
	settlements := make([]OpenAccessContributionEvent, 0, len(events))
	for _, event := range events {
		if event.Kind == OpenAccessSettled {
			settlements = append(settlements, event)
		}
	}
	_, contributors, named, anonymous := openAccessTotals(settlements)
	return contributors, named, anonymous
}

func mapOpenAccessEvents(events map[string]OpenAccessContributionEvent) map[string]OpenAccessContributionEvent {
	result := make(map[string]OpenAccessContributionEvent, len(events))
	for id, event := range events {
		result[id] = cloneOpenAccessEvent(event)
	}
	return result
}

func eventsForPublication(events map[string]OpenAccessContributionEvent, publicationID string) []OpenAccessContributionEvent {
	result := make([]OpenAccessContributionEvent, 0)
	for _, event := range events {
		if event.PublicationID == publicationID {
			result = append(result, cloneOpenAccessEvent(event))
		}
	}
	return result
}

func cloneOpenAccessEvent(event OpenAccessContributionEvent) OpenAccessContributionEvent {
	if event.PublicCredit != nil {
		credit := *event.PublicCredit
		event.PublicCredit = &credit
	}
	return event
}

func sameOpenAccessEvent(left, right OpenAccessContributionEvent) bool {
	if left.AccessAction != right.AccessAction {
		return false
	}
	if left.EventID != right.EventID || left.PublicationID != right.PublicationID || left.Kind != right.Kind || left.Source != right.Source || left.SourceReference != right.SourceReference || left.PersonID != right.PersonID || left.AmountCents != right.AmountCents || left.ReversesEventID != right.ReversesEventID {
		return false
	}
	if !left.AccessStartsAt.Equal(right.AccessStartsAt) || !left.AccessEndsAt.Equal(right.AccessEndsAt) {
		return false
	}
	if left.PublicCredit == nil || right.PublicCredit == nil {
		return left.PublicCredit == nil && right.PublicCredit == nil
	}
	return *left.PublicCredit == *right.PublicCredit
}
