package insider

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

var ErrNotFound = errors.New("not found")

type Store interface {
	DeleteDraft(context.Context, string, *User, time.Time) error
	RecordFunnelEvent(context.Context, FunnelEvent) error
	RecordFunnelCheckout(context.Context, FunnelCheckout) error
	RecordFunnelPayment(context.Context, FunnelPayment) error
	FunnelCounts(context.Context, FunnelFilter) ([]FunnelCount, error)
	PruneFunnel(context.Context, time.Time) error
	TipSharePolicy(context.Context) (TipSharePolicy, error)
	UpdateTipSharePolicy(context.Context, *User, int64, string, *int, map[string]int) error
	PodcastShow(context.Context) (PodcastShow, error)
	SavePodcastShow(context.Context, *PodcastShow, *User, int64) error
	DraftReview(context.Context, string, *User) (*DraftReview, error)
	UpdateDraftReview(context.Context, string, *User, DraftReviewCommand) (*Publication, *DraftReview, error)
	PublicationTemplates(context.Context) ([]*PublicationTemplate, error)
	PublicationTemplate(context.Context, string) (*PublicationTemplate, error)
	SavePublicationTemplate(context.Context, *PublicationTemplate, *User, int64) error
	EnsureGiftLink(context.Context, string, string) (*GiftLink, error)
	GiftLink(context.Context, string) (*GiftLink, error)
	GiftLinksByPerson(context.Context, string) ([]*GiftLink, error)
	ApplyGiftPurchaseEvent(context.Context, GiftPurchaseEvent) error
	ClaimGiftRead(context.Context, string, string, time.Time) (bool, error)
	MemberGiftAllowance(context.Context, string, time.Time) (MemberGiftAllowance, error)
	Stories(context.Context) ([]*StoryCard, error)
	Story(context.Context, string) (*StoryCard, error)
	SaveStory(context.Context, *StoryCard, *User, string) error
	CreateStoryDraft(context.Context, string, *User, string) (*StoryCard, error)
	WeeklyDigestSchedules(context.Context) ([]WeeklyDigestSchedule, error)
	SaveWeeklyDigestSchedule(context.Context, *WeeklyDigestSchedule, int64, time.Time) error
	GenerateWeeklyDigests(context.Context, time.Time, string) error
	DueCampaignReports(context.Context, time.Time) ([]*Delivery, error)
	MergeMailerResults(context.Context, []directMailerResult) ([]directMailerResult, error)
	AcceptBillingLifecycle(context.Context, BillingLifecycleEvent, string) error
	DueRenewalReminders(context.Context, time.Time, int) ([]BillingLifecycleEvent, error)
	ReconcileClosureDeliveries(context.Context, time.Time) error
	SaveServiceClosure(context.Context, ServiceClosure, time.Time) error
	ServiceClosure(context.Context) (*ServiceClosure, error)
	PendingMailerErasures(context.Context, time.Time, int) ([]MailerErasure, error)
	FinishMailerErasure(context.Context, string, time.Time, string) error
	AccountDeleted(context.Context, string) (bool, error)
	BeginAccountDeletion(context.Context, string, string, time.Time) error
	CompleteAccountDeletion(context.Context, string, string, time.Time) (bool, error)
	PendingAccountDeletions(context.Context, time.Time, int) ([]AccountDeletionJob, error)
	RetryAccountDeletion(context.Context, string, time.Time) error
	UnsubscribeCampaign(context.Context, string, string, time.Time) error
	MailerJobAllowed(context.Context, string) (bool, error)
	PendingMailerSuppressions(context.Context, time.Time, int) ([]MailerSuppression, error)
	FinishMailerSuppression(context.Context, string, time.Time, string) error
	List(context.Context, bool) ([]*Publication, error)
	GetBySlug(context.Context, string) (*Publication, error)
	GetByID(context.Context, string) (*Publication, error)
	Save(context.Context, *Publication) error
	SaveEditorial(context.Context, *Publication, *User, time.Time) error
	Search(context.Context, string, int) ([]*Publication, error)
	ReplaceDeliveries(context.Context, string, []*Delivery) error
	Deliveries(context.Context, string) ([]*Delivery, error)
	RecordOpen(context.Context, OpenEvent) error
	ReachStore
	Stats(context.Context, string) (PublicationStats, error)
	PublishNow(context.Context, *Publication) error
	PublishDue(context.Context, time.Time, int) ([]*Publication, error)
	ClaimDeliveries(context.Context, string, time.Time, time.Duration, int) ([]*Delivery, error)
	UpdateDelivery(context.Context, *Delivery) error
	FreezeEmailPayload(context.Context, *Delivery, json.RawMessage) (json.RawMessage, error)
	RequeueWaitingDeliveries(context.Context, []Destination) error
	CancelDelivery(context.Context, string, Destination) error
	SetRecipientCount(context.Context, string, int) error
	UpdateCampaignStats(context.Context, string, PublicationStats) error
	OpenAccessCampaign(context.Context, string) (*OpenAccessCampaign, error)
	ConfigureOpenAccessCampaign(context.Context, string, *OpenAccessCampaign) error
	ApplyOpenAccessEvent(context.Context, OpenAccessContributionEvent) (*OpenAccessCampaign, bool, error)
	ApplyMembershipEvent(context.Context, MembershipCommerceEvent) error
	ApplyArticlePurchaseEvent(context.Context, ArticlePurchaseCommerceEvent) error
	SaveReceipt(context.Context, *Receipt) (bool, error)
	SaveReceiptAdjustment(context.Context, *ReceiptAdjustment) (bool, error)
	ReceiptsByPerson(context.Context, string) ([]Receipt, error)
	ReceiptByIDForPerson(context.Context, string, string) (*Receipt, error)
	EnqueueTransactionalEmail(context.Context, *TransactionalEmailJob) (bool, error)
	ClaimTransactionalEmails(context.Context, string, time.Time, time.Duration, int) ([]*TransactionalEmailJob, error)
	UpdateTransactionalEmail(context.Context, *TransactionalEmailJob) error
	CreatePolicyAccessGrant(context.Context, *AccessGrant) (bool, error)
	ListAccessGrants(context.Context, int) ([]*AccessGrant, error)
	RevokePolicyAccessGrant(context.Context, string, string, string, time.Time) (bool, error)
	HasPaidAccess(context.Context, string, string, time.Time) (bool, error)
	HasMembershipAccess(context.Context, string, time.Time) (bool, error)
	MembershipGrantsByPerson(context.Context, string) ([]*AccessGrant, error)
	AuthorEarningsPreference(context.Context, string) (*AuthorEarningsPreference, error)
	SaveAuthorEarningsPreference(context.Context, *AuthorEarningsPreference) error
	NostrSigning(context.Context, string) (*NostrSigning, error)
	BeginNostrSigning(context.Context, *NostrSigning) error
	UpdateNostrSigning(context.Context, *NostrSigning) error
	GetOrCreateSubscriber(context.Context, string, string) (*Subscriber, error)
	SubscriberByID(context.Context, string) (*Subscriber, error)
	SubscriberByPersonID(context.Context, string) (*Subscriber, error)
	SaveSubscriberToken(context.Context, *SubscriberToken) error
	SaveCheckoutSignup(context.Context, *CheckoutSignup) error
	CheckoutSignup(context.Context, []byte, time.Time) (*CheckoutSignup, error)
	ConsumeCheckoutSignup(context.Context, []byte, time.Time) error
	ConfirmSubscription(context.Context, []byte, time.Time) (*Subscriber, error)
	SubscriberByPreferenceToken(context.Context, []byte, time.Time) (*Subscriber, error)
	SaveSubscriberPreferences(context.Context, string, []SubscriptionPreference, *time.Time, string, time.Time) error
	SaveSubscriberPreferencesVersioned(context.Context, string, string, string, []SubscriptionPreference, *time.Time, string, time.Time) error
	EligibleSubscribers(context.Context, []string, DeliveryMode, time.Time) ([]*Subscriber, error)
	CampaignAudience(context.Context, string) (*CampaignAudience, error)
	FreezeCampaignAudience(context.Context, *CampaignAudience) (*CampaignAudience, error)
	ClaimSubscriberProjections(context.Context, string, time.Time, time.Duration, int) ([]*SubscriberProjection, error)
	UpdateSubscriberProjection(context.Context, *SubscriberProjection) error
}

type MemoryStore struct {
	funnelEvents              map[string]FunnelEvent
	funnelCheckouts           map[string]FunnelCheckout
	funnelPayments            map[string]FunnelPayment
	tipShareHistory           []TipSharePolicy
	articleHeaders            map[string][]byte
	podcastShow               *PodcastShow
	draftReviews              map[string]*DraftReview
	publicationTemplates      map[string]*PublicationTemplate
	giftLinks                 map[string]*GiftLink
	giftEvents                map[string]GiftPurchaseEvent
	giftClaims                []giftClaim
	memberGiftClaims          []memberGiftClaim
	stories                   map[string]*StoryCard
	digestSchedules           map[string]WeeklyDigestSchedule
	xConnection               *XConnection
	youtubeConnection         *YouTubeConnection
	youtubeUploads            map[string]YouTubeUpload
	xArticleStages            map[string]*XArticleStage
	xPosts                    map[string]XPost
	campaignReportAfter       map[string]time.Time
	mailerResults             map[string]directMailerResult
	billingLifecycle          map[string]map[int64]BillingLifecycleEvent
	serviceClosure            *ServiceClosure
	mailerErasures            map[string]*MailerErasure
	accountDeletions          map[string]time.Time
	mailerSuppressions        map[string]*MailerSuppression
	mu                        sync.RWMutex
	publications              map[string]*Publication
	deliveries                map[string][]*Delivery
	opens                     map[string][]OpenEvent
	stats                     map[string]PublicationStats
	reach                     map[string]ReachMetrics
	reachDaily                map[string]map[string]ReachDay
	viewReceipts              map[string]time.Time
	openAccessCampaigns       map[string]*OpenAccessCampaign
	openAccessEvents          map[string]OpenAccessContributionEvent
	membershipEvents          map[string]MembershipCommerceEvent
	articlePurchaseEvents     map[string]ArticlePurchaseCommerceEvent
	receipts                  map[string]*Receipt
	receiptAdjustments        map[string]*ReceiptAdjustment
	transactionalEmails       map[string]*TransactionalEmailJob
	accessGrants              map[string]*AccessGrant
	earningsPreferences       map[string][]*AuthorEarningsPreference
	nostrSignings             map[string]*NostrSigning
	subscribers               map[string]*Subscriber
	subscriberEmails          map[string]string
	subscriberPeople          map[string]string
	subscriberTokens          map[string]*SubscriberToken
	checkoutSignups           map[string]*CheckoutSignup
	subscriptionEvents        []SubscriptionEvent
	campaignAudiences         map[string]*CampaignAudience
	subscriberProjections     map[string]*SubscriberProjection
	deletedTrackingRecipients map[string]bool
	accountDeletionJobs       map[string]*AccountDeletionJob
}

func NewMemoryStore(publications ...*Publication) *MemoryStore {
	store := &MemoryStore{
		giftLinks:                 make(map[string]*GiftLink),
		giftEvents:                make(map[string]GiftPurchaseEvent),
		mailerErasures:            make(map[string]*MailerErasure),
		deletedTrackingRecipients: make(map[string]bool),
		accountDeletionJobs:       make(map[string]*AccountDeletionJob),
		accountDeletions:          make(map[string]time.Time),
		mailerSuppressions:        make(map[string]*MailerSuppression),
		publications:              make(map[string]*Publication), deliveries: make(map[string][]*Delivery),
		opens: make(map[string][]OpenEvent), stats: make(map[string]PublicationStats),
		openAccessCampaigns: make(map[string]*OpenAccessCampaign), openAccessEvents: make(map[string]OpenAccessContributionEvent),
		membershipEvents:      make(map[string]MembershipCommerceEvent),
		articlePurchaseEvents: make(map[string]ArticlePurchaseCommerceEvent),
		receipts:              make(map[string]*Receipt),
		receiptAdjustments:    make(map[string]*ReceiptAdjustment),
		transactionalEmails:   make(map[string]*TransactionalEmailJob),
		accessGrants:          make(map[string]*AccessGrant),
		earningsPreferences:   make(map[string][]*AuthorEarningsPreference),
		nostrSignings:         make(map[string]*NostrSigning),
		subscribers:           make(map[string]*Subscriber),
		subscriberEmails:      make(map[string]string),
		subscriberPeople:      make(map[string]string),
		subscriberTokens:      make(map[string]*SubscriberToken),
		checkoutSignups:       make(map[string]*CheckoutSignup),
		campaignAudiences:     make(map[string]*CampaignAudience),
		subscriberProjections: make(map[string]*SubscriberProjection),
	}
	for _, publication := range publications {
		store.publications[publication.ID] = clonePublication(publication)
		store.ensureStoryLocked(publication)
	}
	return store
}

func (s *MemoryStore) List(_ context.Context, includeDrafts bool) ([]*Publication, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]*Publication, 0, len(s.publications))
	for _, publication := range s.publications {
		if includeDrafts || (publication.Status == StatusPublished && publication.Kind != KindDigest) {
			items = append(items, clonePublication(publication))
		}
	}
	sort.Slice(items, func(i, j int) bool { return publicationTime(items[i]).After(publicationTime(items[j])) })
	return items, nil
}

func (s *MemoryStore) GetBySlug(_ context.Context, slug string) (*Publication, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, publication := range s.publications {
		if publication.Slug == slug && publication.Kind != KindDigest {
			return clonePublication(publication), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) GetByID(_ context.Context, id string) (*Publication, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	publication, ok := s.publications[id]
	if !ok {
		return nil, ErrNotFound
	}
	return clonePublication(publication), nil
}

func (s *MemoryStore) NostrSigning(_ context.Context, publicationID string) (*NostrSigning, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	signing := s.nostrSignings[publicationID]
	if signing == nil {
		return nil, ErrNotFound
	}
	return cloneNostrSigning(signing), nil
}

func (s *MemoryStore) BeginNostrSigning(_ context.Context, signing *NostrSigning) error {
	if signing == nil || signing.PublicationID == "" || signing.RequestID == "" {
		return errors.New("Nostr signing request is incomplete")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nostrSignings[signing.PublicationID] = cloneNostrSigning(signing)
	if p := s.publications[signing.PublicationID]; p != nil {
		p.NostrApprovalRequired = scheduledNostrApprovalRequired(p, signing)
	}
	return nil
}

func (s *MemoryStore) UpdateNostrSigning(_ context.Context, signing *NostrSigning) error {
	if signing == nil {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.nostrSignings[signing.PublicationID]
	if current == nil || current.RequestID != signing.RequestID {
		return ErrNotFound
	}
	s.nostrSignings[signing.PublicationID] = cloneNostrSigning(signing)
	if p := s.publications[signing.PublicationID]; p != nil {
		p.NostrApprovalRequired = scheduledNostrApprovalRequired(p, signing)
	}
	return nil
}

func (s *MemoryStore) Save(_ context.Context, publication *Publication) error {
	if err := publication.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saveLocked(publication)
	return nil
}

func (s *MemoryStore) saveLocked(publication *Publication) {
	publication.NostrApprovalRequired = scheduledNostrApprovalRequired(publication, s.nostrSignings[publication.ID])
	redactPublicationAttribution(publication, s.accountDeletions)
	if publication.ID == "" {
		publication.ID = randomID()
	}
	now := time.Now().UTC()
	if publication.CreatedAt.IsZero() {
		publication.CreatedAt = now
	}
	publication.UpdatedAt = now
	s.publications[publication.ID] = clonePublication(publication)
	s.ensureStoryLocked(publication)
}

func (s *MemoryStore) Search(ctx context.Context, query string, limit int) ([]*Publication, error) {
	items, _ := s.List(ctx, false)
	terms := strings.Fields(strings.ToLower(query))
	type scored struct {
		publication *Publication
		score       int
	}
	matches := make([]scored, 0)
	for _, publication := range items {
		haystacks := []struct {
			value  string
			weight int
		}{
			{publication.Title, 8}, {publication.Dek, 4}, {strings.Join(publication.Tags, " "), 6},
		}
		if publication.EffectiveAccess(time.Now().UTC()) == AccessPublic {
			haystacks = append(haystacks, struct {
				value  string
				weight int
			}{publication.Markdown, 1})
		}
		score := 0
		for _, term := range terms {
			matched := false
			for _, haystack := range haystacks {
				if strings.Contains(strings.ToLower(haystack.value), term) {
					score += haystack.weight
					matched = true
				}
			}
			if !matched {
				score = 0
				break
			}
		}
		if score > 0 {
			matches = append(matches, scored{publication, score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	if limit <= 0 || limit > len(matches) {
		limit = len(matches)
	}
	result := make([]*Publication, 0, limit)
	for _, match := range matches[:limit] {
		result = append(result, match.publication)
	}
	return result, nil
}

func (s *MemoryStore) ReplaceDeliveries(_ context.Context, publicationID string, deliveries []*Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deliveries[publicationID] = cloneDeliveries(deliveries)
	for _, delivery := range s.deliveries[publicationID] {
		if delivery.Destination == DestinationEmail {
			delivery.Payload = s.redactEmailPayloadLocked(delivery.ID, delivery.Payload)
		}
	}
	return nil
}

func (s *MemoryStore) Deliveries(_ context.Context, publicationID string) ([]*Delivery, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneDeliveries(s.deliveries[publicationID]), nil
}

func (s *MemoryStore) RecordOpen(_ context.Context, event OpenEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deletedTrackingRecipients[event.RecipientHash] {
		return nil
	}
	stats := s.stats[event.PublicationID]
	stats.TotalOpens++
	if _, exists := s.opens[event.TokenHash]; !exists {
		stats.UniqueOpens++
	}
	s.opens[event.TokenHash] = append(s.opens[event.TokenHash], event)
	s.stats[event.PublicationID] = stats
	return nil
}

func (s *MemoryStore) Stats(_ context.Context, publicationID string) (PublicationStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.stats[publicationID], nil
}

func (s *MemoryStore) PublishNow(_ context.Context, publication *Publication) error {
	if err := publication.ValidatePublicationPolicy(); err != nil {
		return err
	}
	now := time.Now().UTC()
	publication.Status = StatusPublished
	publishedAt := now
	if publication.PublishedAt != nil {
		publishedAt = publication.PublishedAt.UTC()
	}
	publication.PublishAt = &publishedAt
	publication.PublishedAt = &publishedAt
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	if err := publication.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if closureEffective(s.serviceClosure, now) {
		return ErrServiceClosed
	}
	if current := s.publications[publication.ID]; current != nil && !current.UpdatedAt.Equal(publication.UpdatedAt) {
		return ErrEditorialConflict
	}
	s.saveLocked(publication)
	s.deliveries[publication.ID] = plannedDeliveries(publication, now)
	return nil
}

func (s *MemoryStore) PublishDue(_ context.Context, now time.Time, limit int) ([]*Publication, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if closureEffective(s.serviceClosure, now) {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	var due []*Publication
	for _, publication := range s.publications {
		isDue := publication.Status == StatusScheduled && !publication.NostrApprovalRequired && publication.PublishAt != nil && !publication.PublishAt.After(now)
		needsRepair := publication.Status == StatusPublished && memoryOutboxIncomplete(publication, s.deliveries[publication.ID], now)
		if len(due) >= limit || (!isDue && !needsRepair) {
			continue
		}
		if isDue {
			publication.Status = StatusPublished
			publishedAt := publication.PublishAt.UTC()
			publication.PublishedAt = &publishedAt
			publication.HTML = string(RenderMarkdown(publication.Markdown))
			publication.UpdatedAt = now
			s.publications[publication.ID] = clonePublication(publication)
		}
		existing := s.deliveries[publication.ID]
		for _, planned := range plannedDeliveries(publication, now) {
			found := false
			for _, delivery := range existing {
				if delivery.Destination == planned.Destination {
					found = true
					break
				}
			}
			if !found {
				existing = append(existing, planned)
			}
		}
		s.deliveries[publication.ID] = existing
		due = append(due, clonePublication(publication))
	}
	return due, nil
}

func (s *MemoryStore) ClaimDeliveries(_ context.Context, worker string, now time.Time, lease time.Duration, limit int) ([]*Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if closureEffective(s.serviceClosure, now) {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}
	type candidate struct {
		publicationID string
		index         int
		delivery      *Delivery
	}
	var candidates []candidate
	for publicationID, deliveries := range s.deliveries {
		publication := s.publications[publicationID]
		if !memoryWebPublished(deliveries) && (publication == nil || publication.Kind != KindDigest || publication.Status != StatusPublished) {
			continue
		}
		for index, delivery := range deliveries {
			claimable := delivery.Status == DeliveryPending || delivery.Status == DeliveryFailed ||
				(delivery.Status == DeliveryProcessing && delivery.LeaseUntil != nil && !delivery.LeaseUntil.After(now))
			if !claimable || delivery.AvailableAt.After(now) || delivery.Attempts >= delivery.MaxAttempts || delivery.Destination == DestinationWeb || delivery.Destination == DestinationPodcast || publication == nil || !publication.DeliversTo(delivery.Destination) {
				continue
			}
			candidates = append(candidates, candidate{publicationID: publicationID, index: index, delivery: delivery})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].delivery.AvailableAt.Before(candidates[j].delivery.AvailableAt)
	})
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	claimed := make([]*Delivery, 0, len(candidates))
	for _, candidate := range candidates {
		delivery := candidate.delivery
		delivery.Status = DeliveryProcessing
		delivery.Attempts++
		delivery.LeasedBy = worker
		leaseUntil := now.Add(lease)
		delivery.LeaseUntil = &leaseUntil
		delivery.UpdatedAt = now
		s.deliveries[candidate.publicationID][candidate.index] = delivery
		claimed = append(claimed, cloneDelivery(delivery))
	}
	return claimed, nil
}

func (s *MemoryStore) UpdateDelivery(_ context.Context, update *Delivery) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for index, delivery := range s.deliveries[update.PublicationID] {
		if delivery.ID == update.ID {
			if delivery.Destination == DestinationYouTube && !s.youtubeLeaseLocked(update) {
				return ErrNotFound
			}
			if delivery.Status != DeliveryProcessing || delivery.LeasedBy == "" || delivery.LeasedBy != update.LeasedBy {
				return ErrNotFound
			}
			stored := cloneDelivery(update)
			if stored.Destination == DestinationYouTube && stored.Status == DeliveryPending {
				stored.Attempts = max(0, delivery.Attempts-1)
			}
			if delivery.Destination == DestinationEmail && validEmailPayload(delivery.Payload) {
				stored.Payload = append(json.RawMessage(nil), delivery.Payload...)
			}
			if stored.Destination == DestinationEmail {
				stored.Payload = s.redactEmailPayloadLocked(stored.ID, stored.Payload)
			}
			stored.LeaseUntil = nil
			stored.LeasedBy = ""
			stored.UpdatedAt = time.Now().UTC()
			s.deliveries[update.PublicationID][index] = stored
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) RequeueWaitingDeliveries(_ context.Context, destinations []Destination) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := make(map[Destination]bool, len(destinations))
	for _, destination := range destinations {
		allowed[destination] = true
	}
	now := time.Now().UTC()
	for _, deliveries := range s.deliveries {
		for _, delivery := range deliveries {
			if delivery.Status == DeliveryWaitingConfig && allowed[delivery.Destination] {
				delivery.Status = DeliveryPending
				delivery.LastError = ""
				delivery.AvailableAt = now
				delivery.UpdatedAt = now
			}
		}
	}
	return nil
}

func (s *MemoryStore) CancelDelivery(_ context.Context, publicationID string, destination Destination) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, delivery := range s.deliveries[publicationID] {
		if delivery.Destination == destination && (destination == DestinationEmail || (delivery.Status != DeliveryPublished && delivery.Status != DeliveryAccepted)) {
			if destination == DestinationEmail {
				s.queueCampaignSuppressionLocked(delivery)
			}
			delivery.Status = DeliveryCanceled
			delivery.LeaseUntil = nil
			delivery.LeasedBy = ""
			delivery.UpdatedAt = time.Now().UTC()
			return nil
		}
	}
	return ErrNotFound
}

func (s *MemoryStore) SetRecipientCount(_ context.Context, publicationID string, count int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := s.stats[publicationID]
	stats.Recipients = count
	s.stats[publicationID] = stats
	return nil
}

func (s *MemoryStore) UpdateCampaignStats(_ context.Context, publicationID string, update PublicationStats) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.stats[publicationID]
	update.WebViews = current.WebViews
	update.UniqueOpens, update.TotalOpens = current.UniqueOpens, current.TotalOpens
	update.Sent, update.Delivered = max(current.Sent, update.Sent), max(current.Delivered, update.Delivered)
	update.Bounced, update.Complained = max(current.Bounced, update.Bounced), max(current.Complained, update.Complained)
	s.stats[publicationID] = update
	return nil
}

func publicationTime(publication *Publication) time.Time {
	if publication.PublishedAt != nil {
		return *publication.PublishedAt
	}
	if publication.PublishAt != nil {
		return *publication.PublishAt
	}
	return publication.UpdatedAt
}

func clonePublication(publication *Publication) *Publication {
	if publication == nil {
		return nil
	}
	clone := *publication
	if publication.DigestLinks != nil {
		clone.DigestLinks = make(map[string]string)
		for key, value := range publication.DigestLinks {
			clone.DigestLinks[key] = value
		}
	}
	clone.Tags = append([]string(nil), publication.Tags...)
	clone.Authors = append([]Author(nil), publication.Authors...)
	clone.Contributors = append([]Author(nil), publication.Contributors...)
	clone.PendingRevision = clonePublication(publication.PendingRevision)
	clone.PublicAccessCredits = append([]PublicAccessCredit(nil), publication.PublicAccessCredits...)
	clone.Destinations = append([]Destination(nil), publication.Destinations...)
	clone.EmailStreams = append([]string(nil), publication.EmailStreams...)
	if publication.Media != nil {
		media := *publication.Media
		clone.Media = &media
	}
	if publication.PublicAccessCredit != nil {
		credit := *publication.PublicAccessCredit
		clone.PublicAccessCredit = &credit
	}
	return &clone
}

func cloneDeliveries(deliveries []*Delivery) []*Delivery {
	clones := make([]*Delivery, 0, len(deliveries))
	for _, delivery := range deliveries {
		clones = append(clones, cloneDelivery(delivery))
	}
	return clones
}

func cloneDelivery(delivery *Delivery) *Delivery {
	if delivery == nil {
		return nil
	}
	clone := *delivery
	clone.Payload = append([]byte(nil), delivery.Payload...)
	clone.RelayReceipts = append([]NostrRelayReceipt(nil), delivery.RelayReceipts...)
	if delivery.LeaseUntil != nil {
		value := *delivery.LeaseUntil
		clone.LeaseUntil = &value
	}
	if delivery.CompletedAt != nil {
		value := *delivery.CompletedAt
		clone.CompletedAt = &value
	}
	return &clone
}

func cloneNostrSigning(signing *NostrSigning) *NostrSigning {
	if signing == nil {
		return nil
	}
	clone := *signing
	clone.UnsignedEvent.Tags = cloneTags(signing.UnsignedEvent.Tags)
	if signing.SignedEvent != nil {
		signed := *signing.SignedEvent
		signed.Tags = cloneTags(signing.SignedEvent.Tags)
		clone.SignedEvent = &signed
	}
	if signing.SignedAt != nil {
		value := *signing.SignedAt
		clone.SignedAt = &value
	}
	return &clone
}

func cloneTags(tags [][]string) [][]string {
	clone := make([][]string, len(tags))
	for index := range tags {
		clone[index] = append([]string(nil), tags[index]...)
	}
	return clone
}

// publicationDestinations is shared by the outbox and editorial schedule so
// automatic podcast feeds and selected distribution channels stay in agreement.
func publicationDestinations(publication *Publication, now time.Time) []Destination {
	destinations := []Destination{DestinationWeb}
	seen := map[Destination]bool{DestinationWeb: true}
	if publication.Kind == KindDigest {
		destinations = nil
		seen = map[Destination]bool{}
	}
	for _, destination := range publication.Destinations {
		if !destination.Valid() || seen[destination] {
			continue
		}
		if destination == DestinationPodcast && (publication.Kind != KindPodcast || publication.EffectiveAccess(now) != AccessPublic) {
			continue
		}
		seen[destination] = true
		destinations = append(destinations, destination)
	}
	if publication.Kind == KindPodcast && publication.EffectiveAccess(now) == AccessPublic && !seen[DestinationPodcast] {
		destinations = append(destinations, DestinationPodcast)
	}
	return destinations
}

func plannedDeliveries(publication *Publication, now time.Time) []*Delivery {
	destinations := publicationDestinations(publication, now)
	deliveries := make([]*Delivery, 0, len(destinations))
	for _, destination := range destinations {
		availableAt := now
		if destination == DestinationEmail && publication.EmailSendAt != nil && publication.EmailSendAt.After(availableAt) {
			availableAt = publication.EmailSendAt.UTC()
		}
		status := DeliveryPending
		var completedAt *time.Time
		if destination == DestinationWeb || destination == DestinationPodcast {
			status = DeliveryPublished
			completed := now
			completedAt = &completed
		}
		deliveries = append(deliveries, &Delivery{
			ID: randomID(), PublicationID: publication.ID, Destination: destination,
			Status: status, IdempotencyKey: "publication:" + publication.ID + ":" + string(destination),
			AvailableAt: availableAt, MaxAttempts: 8, CompletedAt: completedAt,
			CreatedAt: now, UpdatedAt: now,
		})
	}
	return deliveries
}

func memoryWebPublished(deliveries []*Delivery) bool {
	for _, delivery := range deliveries {
		if delivery.Destination == DestinationWeb && delivery.Status == DeliveryPublished {
			return true
		}
	}
	return false
}

func memoryOutboxIncomplete(publication *Publication, deliveries []*Delivery, now time.Time) bool {
	existing := make(map[Destination]bool, len(deliveries))
	for _, delivery := range deliveries {
		existing[delivery.Destination] = true
	}
	for _, planned := range plannedDeliveries(publication, now) {
		if !existing[planned.Destination] {
			return true
		}
	}
	return false
}

func randomID() string {
	var value [16]byte
	_, _ = rand.Read(value[:])
	return hex.EncodeToString(value[:])
}

func randomUUID() string {
	value := randomID()
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:]
}
