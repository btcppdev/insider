package insider

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func testArticleHeaders(t *testing.T, store Store) {
	ctx := context.Background()
	server, p, _ := scheduledEditFixture(t, store)
	p.CoverURL, p.XCoverPosition = "/static/insider_white.png", "bottom"
	canonical := server.publisher.canonicalURL(p)
	event := publicationNostrEvent(p, server.config.BaseURL, time.Now())
	headerURL := nostrEventTag(event.Tags, "image")
	if !strings.HasPrefix(headerURL, server.config.BaseURL+"/article-headers/") {
		t.Fatal("Nostr did not use the generated header", headerURL)
	}
	parsed, _ := url.Parse(headerURL)
	get := func(server *Server) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, httptest.NewRequest("GET", parsed.Path, nil))
		return w
	}
	if w := get(server); w.Code != 404 {
		t.Fatal("unprepared public URL generated an image", w.Code)
	}
	if err := server.ensureNostrHeader(ctx, p); err != nil {
		t.Fatal(err)
	}
	w := get(server)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("header is not publicly usable", w.Code, w.Header())
	}
	cover, err := server.socialCover(ctx, p.CoverURL)
	if err != nil {
		t.Fatal(err)
	}
	xJPEG, err := xCoverJPEG(cover, p.XCoverPosition)
	if err != nil || !bytes.Equal(w.Body.Bytes(), xJPEG) {
		t.Fatal("Nostr header differs from the X upload", err)
	}
	key, _, _ := articleHeaderSource(p, canonical)
	// An existing signed URL cannot be overwritten by later requests.
	if err := store.(articleHeaderStore).SaveArticleHeader(ctx, key, []byte("replacement")); err != nil {
		t.Fatal(err)
	}
	freshServer := NewServer(server.config, store, server.logger)
	if reloaded := get(freshServer); reloaded.Code != 200 || !bytes.Equal(reloaded.Body.Bytes(), xJPEG) {
		t.Fatal("stored image changed across server restart")
	}
	request := httptest.NewRequest("GET", parsed.Path, nil)
	request.Header.Set("If-None-Match", w.Header().Get("ETag"))
	conditional := httptest.NewRecorder()
	freshServer.Routes().ServeHTTP(conditional, request)
	if conditional.Code != http.StatusNotModified {
		t.Fatal("header caching failed", conditional.Code)
	}
	p.XCoverPosition = "top"
	if nostrHeaderURL(p, canonical) == headerURL {
		t.Fatal("crop change reused signed image URL")
	}
	if err := freshServer.ensureNostrHeader(ctx, p); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(get(freshServer).Body.Bytes(), xJPEG) {
		t.Fatal("crop edit changed the previous header")
	}
	p.XCoverPosition = ""
	center := nostrHeaderURL(p, canonical)
	p.XCoverPosition = "center"
	if nostrHeaderURL(p, canonical) != center {
		t.Fatal("default crop changed image URL")
	}
}

func TestArticleHeadersMemory(t *testing.T)   { testArticleHeaders(t, NewMemoryStore()) }
func TestArticleHeadersPostgres(t *testing.T) { testArticleHeaders(t, sessionTestStore(t)) }

func TestNostrHeaderMigrationHoldsCoveredSchedules(t *testing.T) {
	store := sessionTestStore(t)
	ctx := context.Background()
	_, covered, _ := scheduledEditFixture(t, store)
	covered.CoverURL = "https://art.example/cover.png"
	if err := store.Save(ctx, covered); err != nil {
		t.Fatal(err)
	}
	_, plain, _ := scheduledEditFixture(t, store)
	_, published, _ := scheduledEditFixture(t, store)
	published.CoverURL, published.Status = covered.CoverURL, StatusPublished
	published.PublishedAt = published.PublishAt
	if err := store.Save(ctx, published); err != nil {
		t.Fatal(err)
	}
	// This test owns an isolated schema. Replay the upgrade over existing rows.
	if _, err := store.pool.Exec(ctx, `DROP TABLE insider_article_headers; DELETE FROM insider_schema_migrations WHERE version='020_nostr_article_headers.sql'`); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetByID(ctx, covered.ID)
	if err != nil || !got.NostrApprovalRequired || got.Status != StatusScheduled || !equalOptionalTime(got.PublishAt, covered.PublishAt) {
		t.Fatal("migration did not safely hold the schedule", got, err)
	}
	for _, original := range []*Publication{plain, published} {
		got, err := store.GetByID(ctx, original.ID)
		if err != nil || got.NostrApprovalRequired != original.NostrApprovalRequired || !got.UpdatedAt.Equal(original.UpdatedAt) {
			t.Fatal("migration changed an unaffected publication", got, err)
		}
	}
	if due, err := store.PublishDue(ctx, covered.PublishAt.Add(time.Minute), 50); err != nil {
		t.Fatal(err)
	} else {
		for _, p := range due {
			if p.ID == covered.ID {
				t.Fatal("migration allowed publishing with the old header approval")
			}
		}
	}
}

type unexpectedHeaderSigner struct{ called bool }

func (s *unexpectedHeaderSigner) Sign(context.Context, NostrEvent, func(string)) (*SignedNostrEvent, error) {
	s.called = true
	return nil, nil
}

func TestNostrHeaderFailurePreventsSigning(t *testing.T) {
	store := NewMemoryStore()
	server, p, _ := scheduledEditFixture(t, store)
	p.CoverURL = "/static/missing-header.png"
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	signer := new(unexpectedHeaderSigner)
	server.nostrSigner = signer
	now := time.Now().UTC().Truncate(time.Second)
	event := publicationNostrEvent(p, server.config.BaseURL, now)
	signing := &NostrSigning{PublicationID: p.ID, RequestID: randomUUID(), State: NostrSigningRequesting, SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, RequestedBy: "reporter", RequestedAt: now, UpdatedAt: now}
	if err := store.BeginNostrSigning(context.Background(), signing); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	server.runNostrSigning(ctx, cancel, p, signing)
	saved, err := store.NostrSigning(context.Background(), p.ID)
	if err != nil || signer.called || saved.State != NostrSigningFailed || !strings.Contains(saved.LastError, "could not load the Nostr header") {
		t.Fatal("missing image reached Bunker", saved, err)
	}
	key, _, _ := articleHeaderSource(p, server.publisher.canonicalURL(p))
	if _, err := store.ArticleHeader(context.Background(), key); err != ErrNotFound {
		t.Fatal("stored failed header", err)
	}
}

func TestLegacyNostrCoverOnlyMatchesPublishedEvent(t *testing.T) {
	p := testPublication()
	base := "https://insider.example"
	event := publicationNostrEvent(p, base, time.Now().UTC().Truncate(time.Second))
	for i, tag := range event.Tags {
		if tag[0] == "image" {
			event.Tags[i] = []string{"image", p.CoverURL}
		}
	}
	signed := toNostrEvent(event)
	if err := signed.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	stored := &NostrSigning{State: NostrSigningSigned, SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, SignedEvent: fromNostrEvent(signed), EventID: signed.ID.Hex(), SignerPubKey: signed.PubKey.Hex()}
	if err := nostrSigningMatches(p, base, stored); err != nil {
		t.Fatal("legacy published event cannot retry", err)
	}
	p.Status = StatusScheduled
	if err := nostrSigningMatches(p, base, stored); err == nil {
		t.Fatal("scheduled event retained old header approval")
	}
	p.Status = StatusPublished
	p.Title += " edited"
	if err := nostrSigningMatches(p, base, stored); err == nil {
		t.Fatal("legacy fallback accepted changed content")
	}
}
