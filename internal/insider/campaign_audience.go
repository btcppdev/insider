package insider

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

// CampaignAudience is the immutable, Insider-authorized recipient snapshot for
// one email delivery. The shared mailer may transport this list and apply its
// global suppression list, but it never expands it from newsletter metadata.
type CampaignAudience struct {
	DeliveryID     string
	PublicationID  string
	IdempotencyKey string
	Streams        []string
	DeliveryMode   DeliveryMode
	Recipients     []CampaignRecipient
	Suppressed     int
	FrozenAt       time.Time
}

type CampaignRecipient struct {
	SubscriberID    string `json:"subscriber_id"`
	Email           string `json:"email"`
	SharedContactID string `json:"shared_contact_id,omitempty"`
}

func (audience *CampaignAudience) Validate() error {
	if audience == nil || strings.TrimSpace(audience.DeliveryID) == "" || strings.TrimSpace(audience.PublicationID) == "" || strings.TrimSpace(audience.IdempotencyKey) == "" {
		return errors.New("campaign audience identity is required")
	}
	if err := validateRecipientSelection(audience.Streams, audience.DeliveryMode); err != nil {
		return err
	}
	seenSubscribers, seenEmails := make(map[string]bool), make(map[string]bool)
	for index := range audience.Recipients {
		recipient := &audience.Recipients[index]
		recipient.SubscriberID = strings.TrimSpace(recipient.SubscriberID)
		recipient.Email = normalizeEmail(recipient.Email)
		recipient.SharedContactID = strings.TrimSpace(recipient.SharedContactID)
		if recipient.SubscriberID == "" || recipient.Email == "" || seenSubscribers[recipient.SubscriberID] || seenEmails[recipient.Email] {
			return errors.New("campaign recipients must have unique subscriber IDs and emails")
		}
		seenSubscribers[recipient.SubscriberID], seenEmails[recipient.Email] = true, true
	}
	if audience.Suppressed < 0 || audience.FrozenAt.IsZero() {
		return errors.New("campaign audience suppression count and frozen time are required")
	}
	sort.Slice(audience.Recipients, func(i, j int) bool { return audience.Recipients[i].Email < audience.Recipients[j].Email })
	return nil
}

func (store *MemoryStore) CampaignAudience(_ context.Context, deliveryID string) (*CampaignAudience, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	if audience := store.campaignAudiences[strings.TrimSpace(deliveryID)]; audience != nil {
		return deliverableCampaignAudience(audience), nil
	}
	return nil, ErrNotFound
}

func (store *MemoryStore) FreezeCampaignAudience(_ context.Context, audience *CampaignAudience) (*CampaignAudience, error) {
	if err := audience.Validate(); err != nil {
		return nil, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if existing := store.campaignAudiences[audience.DeliveryID]; existing != nil {
		return deliverableCampaignAudience(existing), nil
	}
	matchedDelivery := false
	for _, delivery := range store.deliveries[audience.PublicationID] {
		if delivery.ID == audience.DeliveryID && delivery.Destination == DestinationEmail && delivery.IdempotencyKey == audience.IdempotencyKey {
			matchedDelivery = true
			break
		}
	}
	if !matchedDelivery {
		return nil, errors.New("campaign audience does not match its email delivery")
	}
	for _, recipient := range audience.Recipients {
		subscriber := store.subscribers[recipient.SubscriberID]
		if subscriber == nil || normalizeEmail(subscriber.Email) != recipient.Email {
			return nil, errors.New("campaign recipient is not an Insider subscriber")
		}
	}
	store.campaignAudiences[audience.DeliveryID] = cloneCampaignAudience(audience)
	for _, recipient := range audience.Recipients {
		store.queueSubscriberSuppressionsLocked(recipient.SubscriberID, time.Now().UTC())
	}
	return deliverableCampaignAudience(audience), nil
}

func cloneCampaignAudience(audience *CampaignAudience) *CampaignAudience {
	if audience == nil {
		return nil
	}
	clone := *audience
	clone.Streams = append([]string(nil), audience.Streams...)
	clone.Recipients = append([]CampaignRecipient(nil), audience.Recipients...)
	return &clone
}

// Erased recipients remain as identity-only suppression tombstones internally.
// Never hand their empty contact fields to rendering or delivery code.
func deliverableCampaignAudience(audience *CampaignAudience) *CampaignAudience {
	clone := cloneCampaignAudience(audience)
	clone.Recipients = nil
	for _, recipient := range audience.Recipients {
		if recipient.Email != "" {
			clone.Recipients = append(clone.Recipients, recipient)
		}
	}
	return clone
}
