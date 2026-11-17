package insider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testXPublishing(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	p := testPublication()
	p.ID = ""
	p.Slug = "x-" + randomID()
	p.Status = StatusDraft
	p.Kind = KindArticle
	p.Media = nil
	p.Access = AccessMembers
	p.Destinations = []Destination{DestinationWeb, DestinationX}
	p.Markdown = "A private body must never leave Insider"
	p.PermanentPaywallAcknowledged = true
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishNow(ctx, p); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.ClaimDeliveries(ctx, "x-worker", time.Now(), time.Minute, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatal(deliveries, err)
	}
	d := deliveries[0]
	calls := 0
	status := http.StatusCreated
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer user-token" {
			t.Error("missing user authentication")
		}
		var body map[string]string
		if json.NewDecoder(r.Body).Decode(&body) != nil || !strings.Contains(body["text"], "/p/"+p.Slug) || strings.Contains(body["text"], "private body") {
			t.Error("unsafe announcement", body)
		}
		w.WriteHeader(status)
		if status == http.StatusCreated {
			io.WriteString(w, `{"data":{"id":"1234567890"}}`)
		}
	}))
	defer provider.Close()
	x := &XPublisher{Token: "user-token", Store: store.(XPostStore), HTTP: provider.Client(), endpoint: provider.URL}
	for i := 0; i < 2; i++ {
		result, err := x.Deliver(ctx, p, d, "https://insider.example/p/"+p.Slug)
		if err != nil || result.ExternalID != "1234567890" {
			t.Fatal(result, err)
		}
	}
	if calls != 1 {
		t.Fatal("accepted post sent twice")
	}
	// A separate article with an ambiguous provider response must stop retries.
	p.ID = ""
	p.Slug = "unknown-" + randomID()
	p.Status = StatusDraft
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishNow(ctx, p); err != nil {
		t.Fatal(err)
	}
	deliveries, err = store.ClaimDeliveries(ctx, "x-worker", time.Now(), time.Minute, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatal(deliveries, err)
	}
	d = deliveries[0]
	status = 500
	for i := 0; i < 2; i++ {
		if _, err := x.Deliver(ctx, p, d, "https://insider.example/p/"+p.Slug); !errors.Is(err, ErrDeliveryUncertain) {
			t.Fatal("ambiguous send allowed retry", err)
		}
	}
	if calls != 2 {
		t.Fatal("unknown post sent twice")
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", XUserAccessToken: "user-token"}, store, log.New(io.Discard, "", 0))
	server.publisher.X = x
	server.processDelivery(ctx, d)
	saved, err := store.Deliveries(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range saved {
		if v.Destination == DestinationX && v.Status != DeliveryNeedsReview {
			t.Fatal("unknown post not quarantined", v.Status)
		}
	}
}
func TestXPublishingMemory(t *testing.T)   { testXPublishing(t, NewMemoryStore()) }
func TestXPublishingPostgres(t *testing.T) { testXPublishing(t, sessionTestStore(t)) }
