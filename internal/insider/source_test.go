package insider

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArticlePublishesCanonicalMarkdownAndDigest(t *testing.T) {
	publication := testPublication()
	publication.Kind = KindArticle
	publication.Media = nil
	publication.Markdown = "## Exact source\n\nWords, `code`, and punctuation."
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: "https://btcpp.dev"}, NewMemoryStore(publication), log.New(io.Discard, "", 0))

	page := httptest.NewRecorder()
	server.Routes().ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug, nil))
	digest := MarkdownDigest(publication.Markdown)
	if !strings.Contains(page.Body.String(), digest) || !strings.Contains(page.Body.String(), `/p/`+publication.Slug+`/source.md`) {
		t.Fatalf("article omitted its Markdown provenance: %s", page.Body.String())
	}

	source := httptest.NewRecorder()
	server.Routes().ServeHTTP(source, httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug+"/source.md", nil))
	if source.Code != http.StatusOK || source.Body.String() != publication.Markdown {
		t.Fatalf("Markdown source = %d %q", source.Code, source.Body.String())
	}
	if source.Header().Get("Content-Type") != "text/markdown; charset=utf-8" || source.Header().Get("X-Canonical-Markdown-SHA256") != digest || source.Header().Get("Content-Digest") == "" {
		t.Fatalf("Markdown provenance headers = %#v", source.Header())
	}
}

func TestProtectedMarkdownSourceUsesTheSameEntitlementBoundary(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("preview-word ", 90) + "private-tail-marker"
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: "https://btcpp.dev"}, NewMemoryStore(publication), log.New(io.Discard, "", 0))

	preview := httptest.NewRecorder()
	server.Routes().ServeHTTP(preview, httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug+"/source.md", nil))
	if preview.Code != http.StatusOK || strings.Contains(preview.Body.String(), "private-tail-marker") || !strings.Contains(preview.Body.String(), "Continue reading on Bitcoin++ Insider") {
		t.Fatalf("protected Markdown preview leaked or omitted its boundary: %d %s", preview.Code, preview.Body.String())
	}
	if preview.Header().Get("Cache-Control") != "private, no-store" || preview.Header().Get("Vary") != "Cookie" {
		t.Fatalf("protected Markdown cache headers = %#v", preview.Header())
	}

	memberCookie := httptest.NewRecorder()
	server.sessions.Create(memberCookie, &User{Membership: MemberActive})
	request := httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug+"/source.md", nil)
	request.AddCookie(memberCookie.Result().Cookies()[0])
	full := httptest.NewRecorder()
	server.Routes().ServeHTTP(full, request)
	if full.Body.String() != publication.Markdown || !strings.Contains(full.Body.String(), "private-tail-marker") {
		t.Fatalf("member did not receive canonical Markdown: %s", full.Body.String())
	}
}
