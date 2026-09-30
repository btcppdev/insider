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

func TestCampaignAudienceCombinesLocalConsentAndSharedSuppressionThenFreezes(t *testing.T) {
	store := NewMemoryStore()
	first := activateSubscriberForStream(t, store, "first@example.com", SeriesDeepDives.NewsletterStream())
	second := activateSubscriberForStream(t, store, "second@example.com", SeriesDeepDives.NewsletterStream())
	_ = second

	resolverCalls := 0
	resolver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resolverCalls++
		if r.Method != http.MethodPost || r.URL.Path != "/recipient-status" {
			t.Error("wrong suppression route")
		}
		var request struct {
			Recipient string `json:"recipient"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.Recipient == first.Email {
			_, _ = w.Write([]byte(`{"success":true,"code":200,"blocked":false,"reason":""}`))
		} else {
			_, _ = w.Write([]byte(`{"success":true,"code":200,"blocked":true,"reason":"complaint"}`))
		}

	}))
	defer resolver.Close()

	publication := testPublication()
	publication.ID = "10000000-0000-4000-8000-000000000099"
	publication.Slug = "frozen-audience"
	publication.Destinations = []Destination{DestinationWeb, DestinationEmail}
	publication.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	if err := store.PublishNow(context.Background(), publication); err != nil {
		t.Fatal(err)
	}
	var delivery *Delivery
	for _, candidate := range store.deliveries[publication.ID] {
		if candidate.Destination == DestinationEmail {
			delivery = candidate
		}
	}
	if delivery == nil {
		t.Fatal("email delivery missing")
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", MailerEndpoint: resolver.URL, MailerSecret: "mail-secret", MailerFrom: "insider@example.com", MailerDomain: "example.com"}, store, log.New(io.Discard, "", 0))
	audience, err := server.freezeCampaignAudience(context.Background(), publication, delivery)
	if err != nil {
		t.Fatal(err)
	}
	if len(audience.Recipients) != 1 || audience.Recipients[0].SubscriberID != first.ID || audience.Suppressed != 1 {
		t.Fatalf("frozen audience = %#v", audience)
	}

	third := activateSubscriberForStream(t, store, "third@example.com", SeriesDeepDives.NewsletterStream())
	_ = third
	again, err := server.freezeCampaignAudience(context.Background(), publication, delivery)
	if err != nil {
		t.Fatal(err)
	}
	if resolverCalls != 2 || len(again.Recipients) != 1 || !again.FrozenAt.Equal(audience.FrozenAt) {
		t.Fatalf("audience changed after freeze: calls=%d audience=%#v", resolverCalls, again)
	}
}

func TestSharedSuppressionResolverCannotExpandAudience(t *testing.T) {
	resolver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"code":200,"recipients":[{"subscriber_id":"injected","email":"victim@example.com"}]}`))
	}))
	defer resolver.Close()
	server := NewServer(ServerConfig{MailerEndpoint: resolver.URL, MailerSecret: "mail-secret", MailerFrom: "insider@example.com", MailerDomain: "example.com"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	_, err := server.resolveSharedSuppressions(context.Background(), "publication", "delivery", []CampaignRecipient{{SubscriberID: "allowed", Email: "reader@example.com"}})
	if err == nil {
		t.Fatal("shared resolver expanded the Insider-authorized audience")
	}
}

func TestSignedSubscriberLinksAreScopedAndExpire(t *testing.T) {
	secret := []byte("subscriber-link-secret")
	now := time.Now().UTC().Truncate(time.Second)
	token := signedSubscriberLink(secret, subscriberLinkArticle, "subscriber-id", "publication-id", now.Add(time.Hour))
	subscriberID, publicationID, ok := parseSignedSubscriberLink(secret, token, subscriberLinkArticle, now)
	if !ok || subscriberID != "subscriber-id" || publicationID != "publication-id" {
		t.Fatalf("link did not round trip: %q %q %v", subscriberID, publicationID, ok)
	}
	if _, _, ok := parseSignedSubscriberLink(secret, token, subscriberLinkPreferences, now); ok {
		t.Fatal("article link was accepted as a preference link")
	}
	if _, _, ok := parseSignedSubscriberLink(secret, token, subscriberLinkArticle, now.Add(2*time.Hour)); ok {
		t.Fatal("expired subscriber link was accepted")
	}
}

func activateSubscriberForStream(t *testing.T, store *MemoryStore, email, stream string) *Subscriber {
	t.Helper()
	subscriber, err := store.GetOrCreateSubscriber(context.Background(), email, "")
	if err != nil {
		t.Fatal(err)
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	for index := range preferences {
		if preferences[index].Stream == stream {
			preferences[index].Status = SubscriptionSubscribed
		}
	}
	if err := store.SaveSubscriberPreferences(context.Background(), subscriber.ID, preferences, nil, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	subscriber, _ = store.SubscriberByID(context.Background(), subscriber.ID)
	return subscriber
}
