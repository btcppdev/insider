package insider

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExtractArticleContextLinksRecognizesOnlyBitcoinPlusPlusProfilesAndTalks(t *testing.T) {
	markup := `<p><a href="/whois/alice">Alice</a> <a href="https://btcpp.dev/watch/talk-1">The talk</a> <a href="/whois/alice">Alice again</a> <a href="https://example.com/whois/mallory">Mallory</a> <a href="https://btcpp.dev/watch/talk-1/status">Status</a></p>`
	links := extractArticleContextLinks(markup, "https://btcpp.dev")
	if len(links) != 2 {
		t.Fatalf("context links = %#v, want one profile and one talk", links)
	}
	if links[0].URL != "https://btcpp.dev/whois/alice" || links[0].Kind != "bitcoin++ profile" || links[0].Title != "Alice" {
		t.Errorf("profile link = %#v", links[0])
	}
	if links[1].URL != "https://btcpp.dev/watch/talk-1" || links[1].Kind != "bitcoin++ talk" {
		t.Errorf("talk link = %#v", links[1])
	}
}

func TestArticleContextLinksUseCachedOpenGraphMetadata(t *testing.T) {
	var fetches atomic.Int32
	btcpp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, `<html><head><meta property="og:title" content="Alice @ bitcoin++"><meta property="og:description" content="Alice builds useful things."><meta property="og:image" content="/social/alice.jpg"></head></html>`)
	}))
	defer btcpp.Close()

	publication := testPublication()
	publication.Markdown = `[Alice](` + btcpp.URL + `/whois/alice)`
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: btcpp.URL}, NewMemoryStore(publication), log.New(io.Discard, "", 0))

	for range 2 {
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug, nil))
		body := response.Body.String()
		for _, expected := range []string{`aria-label="Authors, sources and links in this article"`, "Alice builds useful things.", `src="` + btcpp.URL + `/social/alice.jpg"`, `href="` + btcpp.URL + `/whois/alice"`} {
			if !strings.Contains(body, expected) {
				t.Errorf("article context is missing %q: %s", expected, body)
			}
		}
	}
	if fetches.Load() != 1 {
		t.Fatalf("metadata fetches = %d, want one cached fetch", fetches.Load())
	}
}

func TestArticleContextDoesNotFetchLinksOutsideMemberPreview(t *testing.T) {
	var fetches atomic.Int32
	btcpp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		_, _ = io.WriteString(w, `<meta property="og:title" content="Private person">`)
	}))
	defer btcpp.Close()

	publication := testPublication()
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("public opening words ", 80) + "\n\n[Private person](" + btcpp.URL + "/whois/private-person)"
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: btcpp.URL}, NewMemoryStore(publication), log.New(io.Discard, "", 0))
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug, nil))

	if fetches.Load() != 0 || strings.Contains(response.Body.String(), "private-person") {
		t.Fatalf("protected context link escaped the member preview: fetches=%d body=%s", fetches.Load(), response.Body.String())
	}
}
