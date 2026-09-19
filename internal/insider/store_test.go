package insider

import (
	"context"
	"testing"
	"time"
)

func TestPublicSearchDoesNotUseMemberOnlyBody(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.Markdown = "opening preview words private-search-marker"
	store := NewMemoryStore(publication)

	results, err := store.Search(context.Background(), "private-search-marker", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 0 {
		t.Fatalf("member-only body was searchable: %#v", results)
	}

	results, err = store.Search(context.Background(), publication.Title, 10)
	if err != nil || len(results) != 1 {
		t.Fatalf("member article metadata should remain searchable: %#v, %v", results, err)
	}
}

func TestPublishNowCreatesOnlySelectedIndependentDeliveries(t *testing.T) {
	publication := testPublication()
	publication.Status = StatusDraft
	publication.Destinations = []Destination{DestinationWeb, DestinationEmail, DestinationNostr}
	publication.EmailStreams = []string{SeriesPodcasts.NewsletterStream()}
	emailAt := time.Now().UTC().Add(2 * time.Hour)
	publication.EmailSendAt = &emailAt
	store := NewMemoryStore(publication)

	if err := store.PublishNow(context.Background(), publication); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.Deliveries(context.Background(), publication.ID)
	if err != nil {
		t.Fatal(err)
	}
	byDestination := make(map[Destination]*Delivery)
	for _, delivery := range deliveries {
		byDestination[delivery.Destination] = delivery
		if delivery.IdempotencyKey == "" || delivery.MaxAttempts != 8 {
			t.Fatalf("delivery lacks durable job metadata: %#v", delivery)
		}
	}
	if byDestination[DestinationWeb].Status != DeliveryPublished {
		t.Fatalf("web was not committed first: %#v", byDestination[DestinationWeb])
	}
	if byDestination[DestinationEmail].Status != DeliveryPending || byDestination[DestinationEmail].AvailableAt.Before(emailAt) {
		t.Fatalf("email was not independently deferred: %#v", byDestination[DestinationEmail])
	}
	if byDestination[DestinationNostr].Status != DeliveryPending {
		t.Fatalf("Nostr was not queued: %#v", byDestination[DestinationNostr])
	}
	if _, exists := byDestination[DestinationX]; exists {
		t.Fatal("unselected X destination was queued")
	}
	if byDestination[DestinationPodcast].Status != DeliveryPublished {
		t.Fatalf("public podcast RSS was not published: %#v", byDestination[DestinationPodcast])
	}
}

func TestDeliveryLeaseExpiresAndCanBeCanceled(t *testing.T) {
	publication := testPublication()
	publication.Destinations = []Destination{DestinationWeb, DestinationNostr}
	store := NewMemoryStore(publication)
	if err := store.PublishNow(context.Background(), publication); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claimed, err := store.ClaimDeliveries(context.Background(), "worker-one", now, time.Minute, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatalf("first claim: %#v %v", claimed, err)
	}
	if claimed[0].Status != DeliveryProcessing || claimed[0].Attempts != 1 {
		t.Fatalf("unexpected first lease: %#v", claimed[0])
	}
	claimedAgain, err := store.ClaimDeliveries(context.Background(), "worker-two", now.Add(30*time.Second), time.Minute, 10)
	if err != nil || len(claimedAgain) != 0 {
		t.Fatalf("live lease was claimed twice: %#v %v", claimedAgain, err)
	}
	claimedAgain, err = store.ClaimDeliveries(context.Background(), "worker-two", now.Add(2*time.Minute), time.Minute, 10)
	if err != nil || len(claimedAgain) != 1 || claimedAgain[0].Attempts != 2 {
		t.Fatalf("expired lease was not recovered: %#v %v", claimedAgain, err)
	}
	if err := store.CancelDelivery(context.Background(), publication.ID, DestinationNostr); err != nil {
		t.Fatal(err)
	}
	claimedAgain[0].Status = DeliveryPublished
	if err := store.UpdateDelivery(context.Background(), claimedAgain[0]); err != ErrNotFound {
		t.Fatalf("canceled work was allowed to complete: %v", err)
	}
}

func TestPublishDueRepairsIncompleteOutbox(t *testing.T) {
	publishAt := time.Now().UTC().Add(-time.Minute)
	publication := testPublication()
	publication.Status = StatusScheduled
	publication.PublishAt = &publishAt
	publication.PublishedAt = nil
	publication.Destinations = []Destination{DestinationWeb, DestinationX}
	store := NewMemoryStore(publication)

	published, err := store.PublishDue(context.Background(), time.Now().UTC(), 10)
	if err != nil || len(published) != 1 || published[0].Status != StatusPublished {
		t.Fatalf("scheduled publication was not published: %#v %v", published, err)
	}
	store.mu.Lock()
	store.deliveries[publication.ID] = store.deliveries[publication.ID][:1]
	store.mu.Unlock()
	repaired, err := store.PublishDue(context.Background(), time.Now().UTC(), 10)
	if err != nil || len(repaired) != 1 {
		t.Fatalf("incomplete outbox was not selected for repair: %#v %v", repaired, err)
	}
	deliveries, _ := store.Deliveries(context.Background(), publication.ID)
	foundX := false
	for _, delivery := range deliveries {
		foundX = foundX || delivery.Destination == DestinationX
	}
	if !foundX {
		t.Fatal("missing X delivery was not repaired")
	}
}
