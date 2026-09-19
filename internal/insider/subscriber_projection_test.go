package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSubscriberProjectionIsMinimalVersionedAndRetriedFromLocalState(t *testing.T) {
	store := NewMemoryStore()
	subscriber, err := store.GetOrCreateSubscriber(context.Background(), "reader@example.com", "00000000-0000-4000-8000-000000000021")
	if err != nil {
		t.Fatal(err)
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	preferences[0].Status = SubscriptionSubscribed
	if err := store.SaveSubscriberPreferences(context.Background(), subscriber.ID, preferences, nil, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var received []subscriberProjectionRequest
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer projection-secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		var request subscriberProjectionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		received = append(received, request)
		_ = json.NewEncoder(w).Encode(map[string]bool{"applied": true})
	}))
	defer endpoint.Close()
	server := NewServer(ServerConfig{ProjectionEndpoint: endpoint.URL, ProjectionToken: "projection-secret"}, store, log.New(io.Discard, "", 0))

	server.processSubscriberProjections(context.Background(), 10)
	if len(received) != 1 || received[0].SubscriberTier != "free" || received[0].NewsletterStatus != "subscribed" || received[0].Version != 1 {
		t.Fatalf("initial projection = %#v", received)
	}
	server.processSubscriberProjections(context.Background(), 10)
	if len(received) != 1 {
		t.Fatalf("unchanged projection was resent: %#v", received)
	}

	for index := range preferences {
		if preferences[index].Status == SubscriptionSubscribed {
			preferences[index].Status = SubscriptionUnsubscribed
		}
	}
	if err := store.SaveSubscriberPreferences(context.Background(), subscriber.ID, preferences, nil, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	server.processSubscriberProjections(context.Background(), 10)
	if len(received) != 2 || received[1].SubscriberTier != "none" || received[1].NewsletterStatus != "not_subscribed" || received[1].Version != 2 {
		t.Fatalf("unsubscribed projection = %#v", received)
	}

	store.mu.Lock()
	store.accessGrants["membership"] = &AccessGrant{
		ID: "membership", PersonID: subscriber.PersonID, Benefit: BenefitMembership,
		StartsAt: time.Now().UTC().Add(-time.Hour), CreatedAt: time.Now().UTC(),
	}
	store.mu.Unlock()
	server.processSubscriberProjections(context.Background(), 10)
	if len(received) != 3 || received[2].SubscriberTier != "paid" || received[2].NewsletterStatus != "not_subscribed" || received[2].Version != 3 {
		t.Fatalf("paid projection = %#v", received)
	}
}
