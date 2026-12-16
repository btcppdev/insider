package insider

import (
	"context"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func approveScheduledTestNostr(t *testing.T, store Store, p *Publication, base string) *NostrSigning {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	event := publicationNostrEvent(p, base, now)
	signing := &NostrSigning{PublicationID: p.ID, RequestedBy: "reporter", RequestID: randomUUID(), State: NostrSigningRequesting, SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, RequestedAt: now, UpdatedAt: now}
	if err := store.BeginNostrSigning(context.Background(), signing); err != nil {
		t.Fatal(err)
	}
	signed := toNostrEvent(event)
	if err := signed.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	signing.State, signing.SignedEvent = NostrSigningSigned, fromNostrEvent(signed)
	signing.SignedAt = &now
	signing.EventID, signing.SignerPubKey = signed.ID.Hex(), signed.PubKey.Hex()
	if err := store.UpdateNostrSigning(context.Background(), signing); err != nil {
		t.Fatal(err)
	}
	return signing
}

func scheduledEditFixture(t *testing.T, store Store) (*Server, *Publication, *User) {
	t.Helper()
	owner := editorialUser("reporter", "insider-reporter")
	p := defaultPublicationTemplate().Content.Draft(owner)
	p.Slug, p.Title, p.Markdown = "scheduled-edits-"+randomID(), "Scheduled article", "The original article."
	p.Status, p.Access, p.XFormat = StatusScheduled, AccessPublic, "article"
	p.PublishAt = pointerTime(time.Now().UTC().Add(time.Hour))
	p.Destinations = []Destination{DestinationWeb, DestinationNostr, DestinationX}
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", DemoMode: true}, store, log.New(io.Discard, "", 0))
	server.nostrSigner, server.nostrPublisher = testNostrSigner{secret: nostr.Generate()}, new(testNostrPublisher)
	return server, p, owner
}

func testScheduledEdits(t *testing.T, store Store) {
	ctx := context.Background()
	server, p, owner := scheduledEditFixture(t, store)
	originalTime := *p.PublishAt
	oldSigning := approveScheduledTestNostr(t, store, p, server.config.BaseURL)
	form := editorialForm(p, "draft")
	form.Set("title", p.Title)
	form.Set("dek", p.Dek)
	form.Set("markdown", p.Markdown)
	form.Set("tags", strings.Join(p.Tags, ","))
	form.Set("cover_url", p.CoverURL)
	form.Set("publish_at", server.calendarLocalTime(p.PublishAt))
	form["destinations"] = []string{"nostr", "x"}
	// Saving an unchanged minute-resolution form preserves seconds and approval.
	if response := editorialRequest(t, server, owner, "POST", "/studio/articles/"+p.ID, form); response.Code != 303 {
		t.Fatalf("no-op save: %d %s", response.Code, response.Body.String())
	}
	p, _ = store.GetByID(ctx, p.ID)
	if p.NostrApprovalRequired || p.Status != StatusScheduled || !p.PublishAt.Equal(originalTime) {
		t.Fatal("no-op save changed schedule or approval", p)
	}
	form.Set("version", p.UpdatedAt.Format(time.RFC3339Nano))
	form.Set("markdown", "The edited article.")
	if response := editorialRequest(t, server, owner, "POST", "/studio/articles/"+p.ID, form); response.Code != 303 {
		t.Fatalf("edited save: %d %s", response.Code, response.Body.String())
	}
	p, _ = store.GetByID(ctx, p.ID)
	if p.Status != StatusScheduled || !p.PublishAt.Equal(originalTime) || !p.NostrApprovalRequired || p.Markdown != "The edited article." {
		t.Fatal("save lost changes, schedule, or approval hold", p)
	}
	response := editorialRequest(t, server, owner, "GET", "/studio/articles/"+p.ID+"/edit", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "New Nostr signature required.") || !strings.Contains(response.Body.String(), "Request updated signature") || !strings.Contains(response.Body.String(), "Return to draft") {
		t.Fatal("missing actionable prompt", response.Code, response.Body.String())
	}
	// A late callback for the old event must not release the new version.
	if err := store.UpdateNostrSigning(ctx, oldSigning); err != nil {
		t.Fatal(err)
	}
	if due, err := store.PublishDue(ctx, originalTime.Add(time.Minute), 50); err != nil || len(due) != 0 {
		t.Fatal("published without renewed approval", due, err)
	}
	if deliveries, err := store.Deliveries(ctx, p.ID); err != nil || len(deliveries) != 0 {
		t.Fatal("created deliveries before approval", deliveries, err)
	}
	approveScheduledTestNostr(t, store, p, server.config.BaseURL)
	if due, err := store.PublishDue(ctx, originalTime.Add(time.Minute), 50); err != nil || len(due) != 1 || due[0].Status != StatusPublished {
		t.Fatal("renewed signature did not release schedule", due, err)
	}
}

func TestScheduledEditsMemory(t *testing.T)   { testScheduledEdits(t, NewMemoryStore()) }
func TestScheduledEditsPostgres(t *testing.T) { testScheduledEdits(t, sessionTestStore(t)) }

func TestScheduledSuggestionRequiresNewNostrSignature(t *testing.T) {
	store := NewMemoryStore()
	server, p, owner := scheduledEditFixture(t, store)
	approveScheduledTestNostr(t, store, p, server.config.BaseURL)
	content := draftContent(p)
	content.Markdown = "An approved suggestion."
	unchanged, review, err := store.UpdateDraftReview(context.Background(), p.ID, owner, DraftReviewCommand{Action: "suggest", PublicationVersion: p.UpdatedAt, Content: content})
	if err != nil || unchanged.NostrApprovalRequired {
		t.Fatal("suggestion changed canonical approval", err)
	}
	changed, _, err := store.UpdateDraftReview(context.Background(), p.ID, owner, DraftReviewCommand{Action: "accept", ID: review.Suggestions[0].ID, Version: 1, PublicationVersion: p.UpdatedAt})
	if err != nil || !changed.NostrApprovalRequired || changed.Status != StatusScheduled || !equalOptionalTime(changed.PublishAt, p.PublishAt) {
		t.Fatal("applied suggestion lost schedule or approval hold", err)
	}
}

func TestScheduledEditPreservesOtherTimesAndCannotUnschedulePublished(t *testing.T) {
	server, store, p, _ := editorialFixture(t)
	p.Status, p.Access = StatusScheduled, AccessMembers
	p.PublishAt = pointerTime(time.Now().Add(time.Hour))
	p.PublicAt = pointerTime(time.Now().Add(2 * time.Hour))
	p.EmailSendAt = pointerTime(time.Now().Add(90 * time.Minute))
	p.Destinations = []Destination{DestinationWeb, DestinationEmail}
	p.EmailStreams = []string{"insider.podcasts"}
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	form := editorialForm(p, "draft")
	form.Set("access", "members")
	form.Set("publish_at", server.calendarLocalTime(p.PublishAt))
	form.Set("public_at", server.calendarLocalTime(p.PublicAt))
	form.Set("email_send_at", server.calendarLocalTime(p.EmailSendAt))
	form.Set("destinations", "email")
	form.Set("email_streams", "insider.podcasts")
	owner := editorialUser("reporter", "insider-reporter")
	response := editorialRequest(t, server, owner, "POST", "/studio/articles/"+p.ID, form)
	if response.Code != 303 {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	saved, _ := store.GetByID(context.Background(), p.ID)
	if !equalOptionalTime(saved.PublishAt, p.PublishAt) || !equalOptionalTime(saved.PublicAt, p.PublicAt) || !equalOptionalTime(saved.EmailSendAt, p.EmailSendAt) {
		t.Fatal("minute-resolution form changed exact schedule")
	}
	saved.Status = StatusPublished
	saved.PublishedAt = saved.PublishAt
	if err := store.Save(context.Background(), saved); err != nil {
		t.Fatal(err)
	}
	form.Set("version", saved.UpdatedAt.Format(time.RFC3339Nano))
	form.Set("action", "unschedule")
	response = editorialRequest(t, server, owner, "POST", "/studio/articles/"+p.ID, form)
	if !strings.Contains(response.Body.String(), "only scheduled stories can be returned to draft") {
		t.Fatal("published story could be unscheduled")
	}
	current, _ := store.GetByID(context.Background(), p.ID)
	if current.Status != StatusPublished {
		t.Fatal("published story became private")
	}
}
