package insider

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBrowseSearchMemory(t *testing.T)   { testBrowseSearch(t, NewMemoryStore()) }
func TestBrowseSearchPostgres(t *testing.T) { testBrowseSearch(t, sessionTestStore(t)) }

func testBrowseSearch(t *testing.T, store Store) {
	ctx := context.Background()
	for i := range 110 {
		p := testPublication()
		p.ID, p.Slug, p.Title = "", fmt.Sprintf("search-%d", i), fmt.Sprintf("Needle story %d", i)
		p.Kind, p.Media, p.Series = KindArticle, nil, SeriesArticles
		if i >= 84 {
			p.Series = SeriesDeepDives
		}
		p.Markdown, p.HTML = "privatebodymarker", "privatebodymarker"
		p.Access = AccessMembers
		if err := store.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	s := NewServer(ServerConfig{BaseURL: "http://example.test"}, store, log.New(io.Discard, "", 0))
	for _, tc := range []struct {
		path  string
		count int
		want  string
	}{
		{"/search", 24, "110 stories"},
		{"/search?q=needle&section=deep-dives", 24, "26 results"},
		{"/search?q=needle&section=deep-dives&page=2", 2, "26 results"},
		{"/search?q=privatebodymarker", 0, "No stories found"},
		{"/search?section=podcasts", 0, "No stories found"},
	} {
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		body := w.Body.String()
		if w.Code != 200 || strings.Count(body, `class="search-result-copy"`) != tc.count || !strings.Contains(body, tc.want) {
			t.Fatalf("%s: %d %s", tc.path, w.Code, body)
		}
		if strings.Contains(tc.path, "section=deep-dives") && (!strings.Contains(body, `name="section" value="deep-dives"`) || !strings.Contains(body, `q=needle&amp;section=deep-dives`)) {
			t.Fatal("search or pagination lost the section/query")
		}
	}
	for _, path := range []string{"/search?section=missing", "/search?page=999999999"} {
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatalf("%s = %d", path, w.Code)
		}
	}
}

func TestSectionSearchRedirectsPreserveFilters(t *testing.T) {
	s := NewServer(ServerConfig{}, NewMemoryStore(), log.New(io.Discard, "", 0))
	for _, tc := range []struct{ from, to string }{{"/sections", "/search"}, {"/sections/podcasts?q=keys&page=2", "/search?page=2&q=keys&section=podcasts"}} {
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", tc.from, nil))
		if w.Code != 301 || w.Header().Get("Location") != tc.to {
			t.Fatalf("redirect %s: %d %s", tc.from, w.Code, w.Header().Get("Location"))
		}
	}
}
