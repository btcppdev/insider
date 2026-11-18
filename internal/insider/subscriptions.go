package insider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type subscriberLinkPurpose string

const (
	subscriberLinkPreferences subscriberLinkPurpose = "preferences"
	subscriberLinkArticle     subscriberLinkPurpose = "article"
	subscriberLinkUnsubscribe subscriberLinkPurpose = "unsubscribe"
)

func signedSubscriberLink(secret []byte, purpose subscriberLinkPurpose, subscriberID, publicationID string, expiresAt time.Time) string {
	payload := strings.Join([]string{string(purpose), strings.TrimSpace(subscriberID), strings.TrimSpace(publicationID), strconv.FormatInt(expiresAt.UTC().Unix(), 10)}, "\n")
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func parseSignedSubscriberLink(secret []byte, raw string, purpose subscriberLinkPurpose, now time.Time) (subscriberID, publicationID string, ok bool) {
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if len(secret) == 0 || len(parts) != 2 {
		return "", "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", "", false
	}
	provided, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(payload)
	if !hmac.Equal(provided, mac.Sum(nil)) {
		return "", "", false
	}
	fields := strings.Split(string(payload), "\n")
	if len(fields) != 4 || fields[0] != string(purpose) || fields[1] == "" {
		return "", "", false
	}
	expiry, err := strconv.ParseInt(fields[3], 10, 64)
	if err != nil || !time.Unix(expiry, 0).After(now) {
		return "", "", false
	}
	if (purpose == subscriberLinkArticle || purpose == subscriberLinkUnsubscribe) && fields[2] == "" {
		return "", "", false
	}
	if purpose == subscriberLinkPreferences && fields[2] != "" {
		return "", "", false
	}
	return fields[1], fields[2], true
}

type SubscriptionStatus string

const (
	SubscriptionNeverSelected SubscriptionStatus = "never_selected"
	SubscriptionSubscribed    SubscriptionStatus = "subscribed"
	SubscriptionUnsubscribed  SubscriptionStatus = "unsubscribed"
)

type DeliveryMode string

const (
	DeliveryAsPublished  DeliveryMode = "as_published"
	DeliveryWeeklyDigest DeliveryMode = "weekly_digest"
)

type SubscriberTokenPurpose string

const (
	SubscriberTokenConfirmation SubscriberTokenPurpose = "confirmation"
	SubscriberTokenPreferences  SubscriberTokenPurpose = "preferences"
)

type NewsletterStream struct {
	ID          string
	Name        string
	Description string
	AllowDigest bool
}

func NewsletterStreams() []NewsletterStream {
	return []NewsletterStream{
		{ID: SeriesLastWeekInBitcoin.NewsletterStream(), Name: SeriesLastWeekInBitcoin.Label(), Description: "The weekly briefing on the Bitcoin ecosystem."},
		{ID: SeriesBitcoinCore.NewsletterStream(), Name: SeriesBitcoinCore.Label(), Description: "A focused weekly digest of Bitcoin Core development."},
		{ID: SeriesDeepDives.NewsletterStream(), Name: SeriesDeepDives.Label(), Description: "Original analysis, investigations, and technical explainers.", AllowDigest: true},
		{ID: SeriesInterviews.NewsletterStream(), Name: SeriesInterviews.Label(), Description: "New conversations with builders and researchers.", AllowDigest: true},
		{ID: SeriesPodcasts.NewsletterStream(), Name: SeriesPodcasts.Label(), Description: "New audio episodes and listening notes.", AllowDigest: true},
		{ID: SeriesFridayShow.NewsletterStream(), Name: SeriesFridayShow.Label(), Description: "The weekly live show and replay."},
	}
}

func newsletterStream(id string) (NewsletterStream, bool) {
	for _, stream := range NewsletterStreams() {
		if stream.ID == id {
			return stream, true
		}
	}
	return NewsletterStream{}, false
}

type SubscriptionPreference struct {
	Stream         string
	Status         SubscriptionStatus
	DeliveryMode   DeliveryMode
	Source         string
	ConsentedAt    *time.Time
	UnsubscribedAt *time.Time
	UpdatedAt      time.Time
}

func (preference SubscriptionPreference) Validate() error {
	stream, ok := newsletterStream(preference.Stream)
	if !ok {
		return fmt.Errorf("unsupported Insider stream %q", preference.Stream)
	}
	if preference.Status != SubscriptionNeverSelected && preference.Status != SubscriptionSubscribed && preference.Status != SubscriptionUnsubscribed {
		return fmt.Errorf("unsupported subscription status %q", preference.Status)
	}
	if preference.DeliveryMode == "" {
		preference.DeliveryMode = DeliveryAsPublished
	}
	if preference.DeliveryMode != DeliveryAsPublished && preference.DeliveryMode != DeliveryWeeklyDigest {
		return fmt.Errorf("unsupported delivery mode %q", preference.DeliveryMode)
	}
	if preference.DeliveryMode == DeliveryWeeklyDigest && !stream.AllowDigest {
		return fmt.Errorf("%s has a fixed publication schedule", stream.Name)
	}
	return nil
}

type Subscriber struct {
	ID              string
	PersonID        string
	Email           string
	SharedContactID string
	PausedUntil     *time.Time
	Preferences     []SubscriptionPreference
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func (subscriber *Subscriber) Active(now time.Time) bool {
	return subscriber.ActiveForStreams(nil, now)
}

func (subscriber *Subscriber) ActiveForStreams(streams []string, now time.Time) bool {
	if subscriber == nil || subscriber.Email == "" || (subscriber.PausedUntil != nil && subscriber.PausedUntil.After(now)) {
		return false
	}
	selected := make(map[string]bool, len(streams))
	for _, stream := range streams {
		selected[stream] = true
	}
	for _, preference := range subscriber.Preferences {
		if preference.Status == SubscriptionSubscribed && (len(selected) == 0 || selected[preference.Stream]) {
			return true
		}
	}
	return false
}

type SubscriptionEvent struct {
	ID             string
	SubscriberID   string
	Stream         string
	PreviousStatus SubscriptionStatus
	Status         SubscriptionStatus
	DeliveryMode   DeliveryMode
	Source         string
	OccurredAt     time.Time
}

type SubscriberToken struct {
	TokenHash    []byte
	SubscriberID string
	Purpose      SubscriberTokenPurpose
	Stream       string
	Source       string
	ExpiresAt    time.Time
	ConsumedAt   *time.Time
	CreatedAt    time.Time
}

func NewSubscriberToken(subscriberID string, purpose SubscriberTokenPurpose, stream, source string, now time.Time, lifetime time.Duration) (string, *SubscriberToken, error) {
	if strings.TrimSpace(subscriberID) == "" {
		return "", nil, errors.New("subscriber is required")
	}
	if purpose != SubscriberTokenConfirmation && purpose != SubscriberTokenPreferences {
		return "", nil, errors.New("subscriber token purpose is invalid")
	}
	if purpose == SubscriberTokenConfirmation {
		if !validNewsletterStream(stream) {
			return "", nil, errors.New("confirmation stream is invalid")
		}
	} else if stream != "" {
		return "", nil, errors.New("preference tokens cannot be limited to one stream")
	}
	if lifetime <= 0 {
		return "", nil, errors.New("subscriber token lifetime must be positive")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	digest := sha256.Sum256(raw)
	now = now.UTC()
	return base64.RawURLEncoding.EncodeToString(raw), &SubscriberToken{
		TokenHash: digest[:], SubscriberID: subscriberID, Purpose: purpose,
		Stream: stream, Source: strings.TrimSpace(source), ExpiresAt: now.Add(lifetime), CreatedAt: now,
	}, nil
}

func subscriberTokenDigest(raw string) ([]byte, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(decoded) != 32 {
		return nil, false
	}
	digest := sha256.Sum256(decoded)
	return digest[:], true
}

func (store *MemoryStore) GetOrCreateSubscriber(_ context.Context, email, personID string) (*Subscriber, error) {
	email = normalizeEmail(email)
	if email == "" {
		return nil, errors.New("subscriber email is required")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if _, deleted := store.accountDeletions[personID]; deleted {
		return nil, ErrAccountDeleted
	}
	if id := store.subscriberEmails[email]; id != "" {
		subscriber := store.subscribers[id]
		if _, deleted := store.accountDeletions[subscriber.PersonID]; deleted {
			return nil, ErrAccountDeleted
		}
		if personID != "" && subscriber.PersonID != "" && personID != subscriber.PersonID {
			return nil, errors.New("email is already linked to another bitcoin++ account")
		}
		if personID != "" && subscriber.PersonID == "" {
			if existing := store.subscriberPeople[personID]; existing != "" && existing != id {
				return nil, errors.New("bitcoin++ account is already linked to another Insider subscriber")
			}
			subscriber.PersonID = personID
			store.subscriberPeople[personID] = id
			subscriber.UpdatedAt = time.Now().UTC()
		}
		return cloneSubscriber(subscriber), nil
	}
	if personID != "" && store.subscriberPeople[personID] != "" {
		return nil, errors.New("bitcoin++ account is already linked to another Insider subscriber")
	}
	now := time.Now().UTC()
	subscriber := &Subscriber{ID: randomUUID(), Email: email, PersonID: personID, CreatedAt: now, UpdatedAt: now}
	for _, stream := range NewsletterStreams() {
		subscriber.Preferences = append(subscriber.Preferences, SubscriptionPreference{
			Stream: stream.ID, Status: SubscriptionNeverSelected, DeliveryMode: DeliveryAsPublished,
			Source: "initial", UpdatedAt: now,
		})
	}
	store.subscribers[subscriber.ID] = subscriber
	store.subscriberEmails[email] = subscriber.ID
	if personID != "" {
		store.subscriberPeople[personID] = subscriber.ID
	}
	return cloneSubscriber(subscriber), nil
}

func (store *MemoryStore) SubscriberByPersonID(_ context.Context, personID string) (*Subscriber, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if id := store.subscriberPeople[strings.TrimSpace(personID)]; id != "" {
		return cloneSubscriber(store.subscribers[id]), nil
	}
	return nil, ErrNotFound
}

func (store *MemoryStore) SubscriberByID(_ context.Context, subscriberID string) (*Subscriber, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	if subscriber := store.subscribers[strings.TrimSpace(subscriberID)]; subscriber != nil {
		return cloneSubscriber(subscriber), nil
	}
	return nil, ErrNotFound
}

func (store *MemoryStore) SaveSubscriberToken(_ context.Context, token *SubscriberToken) error {
	if token == nil || len(token.TokenHash) != sha256.Size || strings.TrimSpace(token.Source) == "" {
		return errors.New("valid subscriber token is required")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.subscribers[token.SubscriberID] == nil {
		return ErrNotFound
	}
	if _, deleted := store.accountDeletions[store.subscribers[token.SubscriberID].PersonID]; deleted {
		return ErrAccountDeleted
	}
	store.subscriberTokens[hex.EncodeToString(token.TokenHash)] = cloneSubscriberToken(token)
	return nil
}

func (store *MemoryStore) ConfirmSubscription(_ context.Context, tokenHash []byte, now time.Time) (*Subscriber, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if closureEffective(store.serviceClosure, now) {
		return nil, ErrServiceClosed
	}
	token := store.subscriberTokens[hex.EncodeToString(tokenHash)]
	if token == nil || token.Purpose != SubscriberTokenConfirmation || token.ConsumedAt != nil || !token.ExpiresAt.After(now) {
		return nil, ErrNotFound
	}
	subscriber := store.subscribers[token.SubscriberID]
	if subscriber == nil {
		return nil, ErrNotFound
	}
	index := subscriberPreferenceIndex(subscriber, token.Stream)
	if index < 0 {
		return nil, errors.New("subscriber stream state is missing")
	}
	previous := subscriber.Preferences[index].Status
	confirmedAt := now.UTC()
	token.ConsumedAt = &confirmedAt
	subscriber.Preferences[index].Status = SubscriptionSubscribed
	subscriber.Preferences[index].DeliveryMode = DeliveryAsPublished
	subscriber.Preferences[index].Source = token.Source
	subscriber.Preferences[index].ConsentedAt = &confirmedAt
	subscriber.Preferences[index].UnsubscribedAt = nil
	subscriber.Preferences[index].UpdatedAt = confirmedAt
	subscriber.UpdatedAt = confirmedAt
	if previous != SubscriptionSubscribed {
		store.subscriptionEvents = append(store.subscriptionEvents, SubscriptionEvent{
			ID: randomUUID(), SubscriberID: subscriber.ID, Stream: token.Stream,
			PreviousStatus: previous, Status: SubscriptionSubscribed, DeliveryMode: DeliveryAsPublished,
			Source: token.Source, OccurredAt: confirmedAt,
		})
	}
	return cloneSubscriber(subscriber), nil
}

func (store *MemoryStore) SubscriberByPreferenceToken(_ context.Context, tokenHash []byte, now time.Time) (*Subscriber, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	token := store.subscriberTokens[hex.EncodeToString(tokenHash)]
	if token == nil || token.Purpose != SubscriberTokenPreferences || !token.ExpiresAt.After(now) {
		return nil, ErrNotFound
	}
	subscriber := store.subscribers[token.SubscriberID]
	if subscriber == nil {
		return nil, ErrNotFound
	}
	return cloneSubscriber(subscriber), nil
}

func (store *MemoryStore) SaveSubscriberPreferences(_ context.Context, subscriberID string, preferences []SubscriptionPreference, pausedUntil *time.Time, source string, now time.Time) error {
	return store.saveSubscriberPreferences(subscriberID, preferences, pausedUntil, source, now, nil)
}

func (store *MemoryStore) SaveSubscriberPreferencesVersioned(_ context.Context, personID, subscriberID, version string, preferences []SubscriptionPreference, pausedUntil *time.Time, source string, now time.Time) error {
	return store.saveSubscriberPreferences(subscriberID, preferences, pausedUntil, source, now, &subscriberPreferenceGuard{PersonID: personID, Version: version})
}

func (store *MemoryStore) saveSubscriberPreferences(subscriberID string, preferences []SubscriptionPreference, pausedUntil *time.Time, source string, now time.Time, guard *subscriberPreferenceGuard) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	subscriber := store.subscribers[subscriberID]
	if subscriber == nil {
		return ErrNotFound
	}
	if _, deleted := store.accountDeletions[subscriber.PersonID]; deleted {
		return ErrAccountDeleted
	}
	if err := guard.check(subscriber); err != nil {
		return err
	}
	if err := validatePreferenceSet(preferences); err != nil {
		return err
	}
	if closureEffective(store.serviceClosure, now) {
		for _, updated := range preferences {
			index := subscriberPreferenceIndex(subscriber, updated.Stream)
			if updated.Status == SubscriptionSubscribed && subscriber.Preferences[index].Status != SubscriptionSubscribed {
				return ErrServiceClosed
			}
		}
	}
	now = now.UTC()
	for _, updated := range preferences {
		index := subscriberPreferenceIndex(subscriber, updated.Stream)
		previous := subscriber.Preferences[index]
		updated.Source = strings.TrimSpace(source)
		updated.UpdatedAt = now
		switch updated.Status {
		case SubscriptionSubscribed:
			if previous.Status != SubscriptionSubscribed {
				value := now
				updated.ConsentedAt = &value
			} else {
				updated.ConsentedAt = previous.ConsentedAt
			}
			updated.UnsubscribedAt = nil
		case SubscriptionUnsubscribed:
			updated.ConsentedAt = previous.ConsentedAt
			value := now
			updated.UnsubscribedAt = &value
		case SubscriptionNeverSelected:
			updated.ConsentedAt = nil
			updated.UnsubscribedAt = nil
		}
		subscriber.Preferences[index] = updated
		if previous.Status != updated.Status || previous.DeliveryMode != updated.DeliveryMode {
			store.subscriptionEvents = append(store.subscriptionEvents, SubscriptionEvent{
				ID: randomUUID(), SubscriberID: subscriber.ID, Stream: updated.Stream,
				PreviousStatus: previous.Status, Status: updated.Status, DeliveryMode: updated.DeliveryMode,
				Source: updated.Source, OccurredAt: now,
			})
		}
	}
	if pausedUntil != nil {
		value := pausedUntil.UTC()
		subscriber.PausedUntil = &value
	} else {
		subscriber.PausedUntil = nil
	}
	subscriber.UpdatedAt = now
	store.queueSubscriberSuppressionsLocked(subscriberID, now)
	return nil
}

func (store *MemoryStore) EligibleSubscribers(_ context.Context, streams []string, mode DeliveryMode, now time.Time) ([]*Subscriber, error) {
	if err := validateRecipientSelection(streams, mode); err != nil {
		return nil, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	wanted := make(map[string]bool, len(streams))
	for _, stream := range streams {
		wanted[stream] = true
	}
	var subscribers []*Subscriber
	for _, subscriber := range store.subscribers {
		if _, deleted := store.accountDeletions[subscriber.PersonID]; deleted {
			continue
		}
		if subscriber.PausedUntil != nil && subscriber.PausedUntil.After(now) {
			continue
		}
		for _, preference := range subscriber.Preferences {
			if wanted[preference.Stream] && preference.Status == SubscriptionSubscribed && preference.DeliveryMode == mode {
				subscribers = append(subscribers, cloneSubscriber(subscriber))
				break
			}
		}
	}
	sort.Slice(subscribers, func(i, j int) bool { return subscribers[i].Email < subscribers[j].Email })
	return subscribers, nil
}

func validatePreferenceSet(preferences []SubscriptionPreference) error {
	if len(preferences) != len(NewsletterStreams()) {
		return errors.New("preferences must include every Insider stream")
	}
	seen := make(map[string]bool, len(preferences))
	for _, preference := range preferences {
		if err := preference.Validate(); err != nil {
			return err
		}
		if seen[preference.Stream] {
			return errors.New("preferences contain a duplicate stream")
		}
		seen[preference.Stream] = true
	}
	return nil
}

func validateRecipientSelection(streams []string, mode DeliveryMode) error {
	if len(streams) == 0 {
		return errors.New("at least one stream is required")
	}
	if mode != DeliveryAsPublished && mode != DeliveryWeeklyDigest {
		return errors.New("delivery mode is invalid")
	}
	seen := make(map[string]bool, len(streams))
	for _, stream := range streams {
		definition, ok := newsletterStream(stream)
		if !ok || seen[stream] {
			return errors.New("stream selection is invalid")
		}
		if mode == DeliveryWeeklyDigest && !definition.AllowDigest {
			return fmt.Errorf("%s does not support weekly digest delivery", definition.Name)
		}
		seen[stream] = true
	}
	return nil
}

func subscriberPreferenceIndex(subscriber *Subscriber, stream string) int {
	for index := range subscriber.Preferences {
		if subscriber.Preferences[index].Stream == stream {
			return index
		}
	}
	return -1
}

func normalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func cloneSubscriber(subscriber *Subscriber) *Subscriber {
	if subscriber == nil {
		return nil
	}
	clone := *subscriber
	clone.Preferences = append([]SubscriptionPreference(nil), subscriber.Preferences...)
	if subscriber.PausedUntil != nil {
		value := *subscriber.PausedUntil
		clone.PausedUntil = &value
	}
	for index := range clone.Preferences {
		if clone.Preferences[index].ConsentedAt != nil {
			value := *clone.Preferences[index].ConsentedAt
			clone.Preferences[index].ConsentedAt = &value
		}
		if clone.Preferences[index].UnsubscribedAt != nil {
			value := *clone.Preferences[index].UnsubscribedAt
			clone.Preferences[index].UnsubscribedAt = &value
		}
	}
	return &clone
}

func cloneSubscriberToken(token *SubscriberToken) *SubscriberToken {
	if token == nil {
		return nil
	}
	clone := *token
	clone.TokenHash = bytes.Clone(token.TokenHash)
	if token.ConsumedAt != nil {
		value := *token.ConsumedAt
		clone.ConsumedAt = &value
	}
	return &clone
}
