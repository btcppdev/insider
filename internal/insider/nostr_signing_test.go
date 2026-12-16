package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

type testNostrSigner struct {
	secret nostr.SecretKey
}

func (signer testNostrSigner) Sign(_ context.Context, event NostrEvent, onAuthorization func(string)) (*SignedNostrEvent, error) {
	onAuthorization("http://localhost/authorize?request=insider-test")
	signed := toNostrEvent(event)
	if err := signed.Sign(signer.secret); err != nil {
		return nil, err
	}
	return fromNostrEvent(signed), nil
}

type testNostrPublisher struct {
	mu     sync.Mutex
	events []*SignedNostrEvent
}

func (publisher *testNostrPublisher) Publish(_ context.Context, event *SignedNostrEvent) ([]NostrRelayReceipt, error) {
	publisher.mu.Lock()
	defer publisher.mu.Unlock()
	copy := *event
	publisher.events = append(publisher.events, &copy)
	return []NostrRelayReceipt{{Relay: "wss://relay.example", Status: "accepted"}}, nil
}

func (publisher *testNostrPublisher) Events() []*SignedNostrEvent {
	publisher.mu.Lock()
	defer publisher.mu.Unlock()
	return append([]*SignedNostrEvent(nil), publisher.events...)
}

func TestNostrSigningMatchesOnlyExactPublication(t *testing.T) {
	publication := testPublication()
	publication.Status = StatusDraft
	publication.PublishedAt = nil
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("public context ", 30) + "private-finish-marker"
	publishAt := time.Date(2026, time.September, 20, 15, 0, 0, 0, time.UTC)
	publication.PublishAt = &publishAt
	createdAt := time.Date(2026, time.September, 14, 18, 0, 0, 0, time.UTC)
	event := publicationNostrEvent(publication, "https://insider.btcpp.dev", createdAt)
	signed := toNostrEvent(event)
	if err := signed.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	stored := &NostrSigning{
		PublicationID: publication.ID,
		State:         NostrSigningSigned,
		SourceDigest:  nostrSourceDigest(event),
		UnsignedEvent: event,
		SignedEvent:   fromNostrEvent(signed),
		EventID:       signed.ID.Hex(),
		SignerPubKey:  signed.PubKey.Hex(),
	}
	if err := nostrSigningMatches(publication, "https://insider.btcpp.dev", stored); err != nil {
		t.Fatalf("exact event did not match: %v", err)
	}
	if strings.Contains(stored.SignedEvent.Content, "private-finish-marker") {
		t.Fatal("protected body was included in the signed public event")
	}
	if !strings.HasSuffix(stored.SignedEvent.Content, "[Read the full article on bitcoin++ Insider Edition](<https://insider.btcpp.dev/p/relay-policy>)") {
		t.Fatal("the approved Nostr event did not include the paywall continuation link")
	}
	timestampChanged := *stored
	timestampEvent := *stored.SignedEvent
	timestampEvent.CreatedAt++
	timestampChanged.SignedEvent = &timestampEvent
	if err := nostrSigningMatches(publication, "https://insider.btcpp.dev", &timestampChanged); err == nil {
		t.Fatal("a changed signing timestamp retained the item-specific authorization")
	}

	publication.Title = "Revised after approval"
	if err := nostrSigningMatches(publication, "https://insider.btcpp.dev", stored); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("revised publication retained signing authorization: %v", err)
	}
}

func TestScheduledNostrEventFreezesAccessAtPublicationTime(t *testing.T) {
	publication := testPublication()
	publication.Status = StatusScheduled
	publication.PublishedAt = nil
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("opening signal ", 30) + "private-finish-marker"
	publicAt := time.Date(2026, time.September, 20, 14, 0, 0, 0, time.UTC)
	publishAt := publicAt.Add(time.Hour)
	publication.PublicAt = &publicAt
	publication.PublishAt = &publishAt

	event := publicationNostrEvent(publication, "https://insider.btcpp.dev", publicAt.Add(-24*time.Hour))
	if event.Content != publication.Markdown || nostrEventTag(event.Tags, "access") != "" {
		t.Fatalf("story public at publication time was signed as protected: %#v", event)
	}

	publicAt = publishAt.Add(time.Hour)
	publication.PublicAt = &publicAt
	event = publicationNostrEvent(publication, "https://insider.btcpp.dev", publicAt.Add(-24*time.Hour))
	if strings.Contains(event.Content, "private-finish-marker") || nostrEventTag(event.Tags, "access") != "members" {
		t.Fatalf("story protected at publication time leaked into signed event: %#v", event)
	}
}

func nostrEventTag(tags [][]string, name string) string {
	for _, tag := range tags {
		if len(tag) == 2 && tag[0] == name {
			return tag[1]
		}
	}
	return ""
}

func TestNostrSigningApprovalAndDeliveryPipeline(t *testing.T) {
	publication := testPublication()
	publication.CoverURL = "/static/insider_white.png"
	publication.Status = StatusDraft
	publication.PublishedAt = nil
	publication.PublishAt = nil
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("reader-visible opening ", 30) + "private-finish-marker"
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	publication.Destinations = []Destination{DestinationWeb, DestinationNostr}
	store := NewMemoryStore(publication)
	relay := new(testNostrPublisher)
	server := NewServer(ServerConfig{
		BaseURL: "https://insider.btcpp.dev",
		NostrSigner: testNostrSigner{
			secret: nostr.Generate(),
		},
		NostrPublisher: relay,
	}, store, log.New(io.Discard, "", 0))

	sessionRecorder := httptest.NewRecorder()
	server.sessions.Create(sessionRecorder, &User{Author: Author{PersonID: "editor", Name: "Editor"}, Roles: []string{"insider-editor"}})
	cookies := sessionRecorder.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("editor session cookie was not created")
	}
	probe := httptest.NewRequest(http.MethodGet, "/", nil)
	probe.AddCookie(cookies[0])
	_, csrf := server.sessions.Current(probe)

	form := url.Values{"csrf": {csrf}}
	request := httptest.NewRequest(http.MethodPost, "/studio/articles/"+publication.ID+"/nostr-signing", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookies[0])
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("start signing status=%d body=%s", response.Code, response.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	var signing *NostrSigning
	for time.Now().Before(deadline) {
		var err error
		signing, err = store.NostrSigning(context.Background(), publication.ID)
		if err == nil && signing.State == NostrSigningSigned {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if signing == nil || signing.State != NostrSigningSigned || signing.SignedAt == nil {
		t.Fatalf("exact event was not signed: %#v", signing)
	}
	if err := nostrSigningMatches(publication, server.config.BaseURL, signing); err != nil {
		t.Fatalf("stored signature is not current: %v", err)
	}
	editRequest := httptest.NewRequest(http.MethodGet, "/studio/articles/"+publication.ID+"/edit", nil)
	editRequest.AddCookie(cookies[0])
	editResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(editResponse, editRequest)
	if body := editResponse.Body.String(); editResponse.Code != http.StatusOK || !strings.Contains(body, "Paid members · preview leaves Insider") || !strings.Contains(body, "Signed and current") {
		t.Fatalf("editor did not explain signed paywall boundary: status=%d body=%s", editResponse.Code, body)
	}

	statusRequest := httptest.NewRequest(http.MethodGet, "/studio/articles/"+publication.ID+"/nostr-signing", nil)
	statusRequest.AddCookie(cookies[0])
	statusResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(statusResponse, statusRequest)
	var status struct {
		State   NostrSigningState `json:"state"`
		Current bool              `json:"current"`
		EventID string            `json:"event_id"`
	}
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &status); err != nil || !status.Current || status.State != NostrSigningSigned || status.EventID == "" {
		t.Fatalf("signing status=%d %#v err=%v", statusResponse.Code, status, err)
	}

	publishRequest := httptest.NewRequest(http.MethodPost, "/studio/articles/"+publication.ID+"/publish", strings.NewReader(form.Encode()))
	publishRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	publishRequest.AddCookie(cookies[0])
	publishResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(publishResponse, publishRequest)
	if publishResponse.Code != http.StatusSeeOther {
		t.Fatalf("publish status=%d body=%s", publishResponse.Code, publishResponse.Body.String())
	}
	server.processDeliveries(context.Background(), 10)

	events := relay.Events()
	if len(events) != 1 || events[0].ID != signing.EventID {
		t.Fatalf("relay received %#v, want signed event %s", events, signing.EventID)
	}
	if strings.Contains(events[0].Content, "private-finish-marker") {
		t.Fatal("relay delivery leaked the paid body")
	}
	deliveries, err := store.Deliveries(context.Background(), publication.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range deliveries {
		if delivery.Destination != DestinationNostr {
			continue
		}
		if delivery.Status != DeliveryPublished || delivery.ExternalID != signing.EventID || !json.Valid(delivery.Payload) {
			t.Fatalf("Nostr delivery did not retain signed event evidence: %#v", delivery)
		}
		receipts := nostrRelayReceipts(delivery.Payload)
		if len(receipts) != 1 || receipts[0].Relay != "wss://relay.example" || receipts[0].Status != "accepted" {
			t.Fatalf("relay acknowledgement was not retained: %#v", receipts)
		}
		return
	}
	t.Fatal("Nostr delivery was not created")
}

func TestBunkerAuthorizationURLIsRestricted(t *testing.T) {
	for _, valid := range []string{
		"https://bunker.btcpp.dev/authorize?request=abc",
		"http://localhost/authorize?request=abc",
	} {
		if !safeBunkerAuthorizationURL(valid) {
			t.Errorf("safe URL rejected: %s", valid)
		}
	}
	for _, invalid := range []string{
		"https://evil.example/authorize?request=abc",
		"https://bunker.btcpp.dev/not-authorize?request=abc",
		"https://bunker.btcpp.dev/authorize",
		"https://user@bunker.btcpp.dev/authorize?request=abc",
	} {
		if safeBunkerAuthorizationURL(invalid) {
			t.Errorf("unsafe URL accepted: %s", invalid)
		}
	}
}

func TestExpiredBunkerApprovalCanBeRetried(t *testing.T) {
	publication := testPublication()
	publication.Status = StatusDraft
	store := NewMemoryStore(publication)
	requestedAt := time.Now().UTC().Add(-nostrSigningLifetime - time.Minute)
	signing := &NostrSigning{
		PublicationID: publication.ID,
		RequestID:     randomUUID(),
		State:         NostrSigningAwaitingApproval,
		SourceDigest:  strings.Repeat("a", 64),
		UnsignedEvent: NostrEvent{Kind: 30023},
		RequestedBy:   "editor",
		RequestedAt:   requestedAt,
		UpdatedAt:     requestedAt,
	}
	if err := store.BeginNostrSigning(context.Background(), signing); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev"}, store, log.New(io.Discard, "", 0))
	expired := server.expireNostrSigning(context.Background(), signing)
	if expired.State != NostrSigningFailed || expired.AuthorizationURL != "" || !strings.Contains(expired.LastError, "expired") {
		t.Fatalf("expired approval remained active: %#v", expired)
	}
}
