package insider

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPodcastArchiveListsPublishedEpisodesWithoutExposingMedia(t *testing.T) {
	now := time.Now().UTC()
	episode := func(slug string, status PublicationStatus, access AccessLevel, age time.Duration) *Publication {
		publication := testPublication()
		publication.ID, publication.Slug, publication.Title = slug, slug, "Episode "+slug
		publication.Status, publication.Access = status, access
		published := now.Add(-age)
		publication.PublishedAt = &published
		publication.Media.URL = "https://media.example/" + slug + ".mp3"
		publication.Markdown, publication.HTML = "Private episode transcript", "<p>Private episode transcript</p>"
		return publication
	}
	public := episode("public-episode", StatusPublished, AccessPublic, time.Hour)
	members := episode("members-episode", StatusPublished, AccessMembers, 2*time.Hour)
	draft := episode("draft-episode", StatusDraft, AccessPublic, 0)
	scheduled := episode("scheduled-episode", StatusScheduled, AccessPublic, 0)
	article := episode("article-not-episode", StatusPublished, AccessPublic, 0)
	article.Kind, article.Media = KindArticle, nil
	store := NewMemoryStore(members, draft, article, public, scheduled)
	server := NewServer(ServerConfig{BaseURL: "https://insider.example"}, store, log.New(io.Discard, "", 0))
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/podcasts", nil))
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("podcast archive response: %d %s", response.Code, body)
	}
	for _, expected := range []string{public.Title, members.Title, `/p/public-episode`, `/p/members-episode`, `href="/podcast/feed.xml">Subscribe via RSS`, `href="/podcasts" aria-current="page">Podcasts`, `rel="canonical" href="https://insider.example/podcasts"`, `property="og:url" content="https://insider.example/podcasts"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("podcast archive missing %q", expected)
		}
	}
	for _, hidden := range []string{draft.Title, scheduled.Title, article.Title, members.Media.URL, public.Media.URL, members.Markdown} {
		if strings.Contains(body, hidden) {
			t.Errorf("podcast archive exposed %q", hidden)
		}
	}
	if strings.Index(body, public.Title) > strings.Index(body, members.Title) {
		t.Error("podcast episodes are not ordered newest first")
	}
	response = httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/podcast/feed.xml", nil))
	if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "application/rss+xml") {
		t.Fatalf("podcast feed is no longer available: %d", response.Code)
	}
}

func TestPodcastArchiveEmptyState(t *testing.T) {
	server := NewServer(ServerConfig{BaseURL: "https://insider.example"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/podcasts", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "No episodes published yet.") || !strings.Contains(response.Body.String(), `href="/podcast/feed.xml">Subscribe via RSS`) {
		t.Fatalf("empty podcast archive: %d %s", response.Code, response.Body.String())
	}
}
