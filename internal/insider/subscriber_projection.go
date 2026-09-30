package insider

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

type SubscriberProjection struct {
	SubscriberID     string
	PersonID         string
	SubscriberTier   string
	NewsletterStatus string
	Version          int64
	State            string
	Attempts         int
	AvailableAt      time.Time
	LeaseUntil       *time.Time
	LeasedBy         string
	LastError        string
	AsOf             time.Time
	UpdatedAt        time.Time
}

func projectionValues(subscriber *Subscriber, grants map[string]*AccessGrant, now time.Time) (string, string) {
	newsletterStatus := "not_subscribed"
	for _, preference := range subscriber.Preferences {
		if preference.Status == SubscriptionSubscribed {
			newsletterStatus = "subscribed"
			break
		}
	}
	tier := "none"
	if newsletterStatus == "subscribed" {
		tier = "free"
	}
	for _, grant := range grants {
		if grant.PersonID == subscriber.PersonID && grant.Benefit == BenefitMembership && grant.activeAt(now) {
			tier = "paid"
			break
		}
	}
	return tier, newsletterStatus
}

func (store *MemoryStore) ClaimSubscriberProjections(_ context.Context, worker string, now time.Time, lease time.Duration, maximum int) ([]*SubscriberProjection, error) {
	worker = strings.TrimSpace(worker)
	if worker == "" || lease <= 0 || maximum <= 0 {
		return nil, errors.New("valid projection claim is required")
	}
	now = now.UTC()
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, subscriber := range store.subscribers {
		if _, deleted := store.accountDeletions[subscriber.PersonID]; deleted {
			delete(store.subscriberProjections, subscriber.ID)
			continue
		}
		if strings.TrimSpace(subscriber.PersonID) == "" {
			continue
		}
		tier, newsletterStatus := projectionValues(subscriber, store.accessGrants, now)
		current := store.subscriberProjections[subscriber.ID]
		if current == nil {
			store.subscriberProjections[subscriber.ID] = &SubscriberProjection{
				SubscriberID: subscriber.ID, PersonID: subscriber.PersonID, SubscriberTier: tier,
				NewsletterStatus: newsletterStatus, Version: 1, State: "pending",
				AvailableAt: now, AsOf: now, UpdatedAt: now,
			}
			continue
		}
		if current.PersonID != subscriber.PersonID || current.SubscriberTier != tier || current.NewsletterStatus != newsletterStatus {
			current.PersonID, current.SubscriberTier, current.NewsletterStatus = subscriber.PersonID, tier, newsletterStatus
			current.Version++
			current.State, current.AvailableAt, current.LeaseUntil, current.LeasedBy, current.LastError = "pending", now, nil, "", ""
			current.AsOf, current.UpdatedAt = now, now
		}
	}
	candidates := make([]*SubscriberProjection, 0)
	for _, projection := range store.subscriberProjections {
		claimable := projection.State == "pending" || projection.State == "processing" && (projection.LeaseUntil == nil || !projection.LeaseUntil.After(now))
		if claimable && !projection.AvailableAt.After(now) {
			candidates = append(candidates, projection)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].UpdatedAt.Before(candidates[j].UpdatedAt) })
	if len(candidates) > maximum {
		candidates = candidates[:maximum]
	}
	claimed := make([]*SubscriberProjection, 0, len(candidates))
	for _, projection := range candidates {
		until := now.Add(lease)
		projection.State, projection.Attempts, projection.LeasedBy, projection.LeaseUntil = "processing", projection.Attempts+1, worker, &until
		projection.UpdatedAt = now
		clone := *projection
		claimed = append(claimed, &clone)
	}
	return claimed, nil
}

func (store *MemoryStore) UpdateSubscriberProjection(_ context.Context, update *SubscriberProjection) error {
	if update == nil || (update.State != "pending" && update.State != "sent") {
		return errors.New("valid projection update is required")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	current := store.subscriberProjections[update.SubscriberID]
	if current == nil || current.Version != update.Version || current.State != "processing" || current.LeasedBy != update.LeasedBy {
		return ErrNotFound
	}
	clone := *update
	clone.LeaseUntil, clone.LeasedBy, clone.UpdatedAt = nil, "", time.Now().UTC()
	store.subscriberProjections[update.SubscriberID] = &clone
	return nil
}
