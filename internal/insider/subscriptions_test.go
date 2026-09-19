package insider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSubscriberConsentPreferencesAndAudienceSelection(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Date(2026, time.September, 14, 18, 0, 0, 0, time.UTC)
	subscriber, err := store.GetOrCreateSubscriber(ctx, " Reader@Example.COM ", "person-1")
	if err != nil || subscriber.Email != "reader@example.com" || len(subscriber.Preferences) != len(NewsletterStreams()) {
		t.Fatalf("create subscriber: %#v, %v", subscriber, err)
	}
	for _, preference := range subscriber.Preferences {
		if preference.Status != SubscriptionNeverSelected {
			t.Fatalf("signup implied consent for %s: %#v", preference.Stream, preference)
		}
	}

	raw, token, err := NewSubscriberToken(subscriber.ID, SubscriberTokenConfirmation, SeriesDeepDives.NewsletterStream(), "homepage-deep-dives", now, 48*time.Hour)
	if err != nil || raw == "" {
		t.Fatal(err)
	}
	if err := store.SaveSubscriberToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	digest, ok := subscriberTokenDigest(raw)
	if !ok {
		t.Fatal("confirmation token did not round trip")
	}
	confirmed, err := store.ConfirmSubscription(ctx, digest, now.Add(time.Minute))
	if err != nil || !confirmed.Active(now.Add(time.Minute)) {
		t.Fatalf("confirm subscription: %#v, %v", confirmed, err)
	}
	if _, err := store.ConfirmSubscription(ctx, digest, now.Add(2*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("confirmation token was reusable: %v", err)
	}
	eligible, err := store.EligibleSubscribers(ctx, []string{SeriesDeepDives.NewsletterStream()}, DeliveryAsPublished, now.Add(time.Minute))
	if err != nil || len(eligible) != 1 || eligible[0].ID != subscriber.ID {
		t.Fatalf("confirmed audience: %#v, %v", eligible, err)
	}

	preferences := append([]SubscriptionPreference(nil), confirmed.Preferences...)
	for index := range preferences {
		switch preferences[index].Stream {
		case SeriesInterviews.NewsletterStream():
			preferences[index].Status = SubscriptionSubscribed
			preferences[index].DeliveryMode = DeliveryAsPublished
		case SeriesPodcasts.NewsletterStream():
			preferences[index].Status = SubscriptionSubscribed
			preferences[index].DeliveryMode = DeliveryWeeklyDigest
		}
	}
	if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, nil, "preference-link", now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	eligible, err = store.EligibleSubscribers(ctx, []string{SeriesDeepDives.NewsletterStream(), SeriesInterviews.NewsletterStream()}, DeliveryAsPublished, now.Add(3*time.Minute))
	if err != nil || len(eligible) != 1 {
		t.Fatalf("multi-stream audience was not deduplicated: %#v, %v", eligible, err)
	}
	weekly, err := store.EligibleSubscribers(ctx, []string{SeriesPodcasts.NewsletterStream()}, DeliveryWeeklyDigest, now.Add(3*time.Minute))
	if err != nil || len(weekly) != 1 {
		t.Fatalf("weekly audience: %#v, %v", weekly, err)
	}

	pausedUntil := now.Add(7 * 24 * time.Hour)
	if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, &pausedUntil, "preference-link", now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	eligible, err = store.EligibleSubscribers(ctx, []string{SeriesDeepDives.NewsletterStream()}, DeliveryAsPublished, now.Add(5*time.Minute))
	if err != nil || len(eligible) != 0 {
		t.Fatalf("paused subscriber remained eligible: %#v, %v", eligible, err)
	}
	if len(store.subscriptionEvents) != 3 {
		t.Fatalf("consent history = %#v", store.subscriptionEvents)
	}
}

func TestPreferenceTokenIsOpaqueExpiringAndReadOnly(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	now := time.Date(2026, time.September, 14, 18, 0, 0, 0, time.UTC)
	subscriber, _ := store.GetOrCreateSubscriber(ctx, "reader@example.com", "")
	raw, token, err := NewSubscriberToken(subscriber.ID, SubscriberTokenPreferences, "", "confirmation", now, 90*24*time.Hour)
	if err != nil || raw == "" || len(raw) < 40 {
		t.Fatalf("mint preference token: %q %v", raw, err)
	}
	if err := store.SaveSubscriberToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	digest, _ := subscriberTokenDigest(raw)
	if _, err := store.SubscriberByPreferenceToken(ctx, digest, now.Add(89*24*time.Hour)); err != nil {
		t.Fatalf("valid preference token: %v", err)
	}
	if _, err := store.SubscriberByPreferenceToken(ctx, digest, now.Add(91*24*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired preference token: %v", err)
	}
}
