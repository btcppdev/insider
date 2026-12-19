package insider

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestArchivesFilterPublishedStoriesAndPreserveBylines(t *testing.T) {
	tuma := Author{PersonID: profileAuthorID, PublicID: "tumabitcoiner", Name: "Tuma"}
	guest := Author{LegacyID: "substack:guest", Name: "Guest"}
	story := func(id string, authors []Author, series PublicationSeries, status PublicationStatus) *Publication {
		p := testPublication()
		p.ID, p.Slug, p.Title = id, id, "Title "+id
		p.Authors, p.Series, p.Status, p.Kind = authors, series, status, KindArticle
		p.Markdown, p.HTML = "Private complete manuscript", "Private complete manuscript"
		return p
	}
	one := story("core-one", []Author{tuma}, SeriesBitcoinCore, StatusPublished)
	latest := time.Now().UTC()
	one.PublishedAt = &latest
	old := tuma
	old.PublicID = "old-tuma"
	two := story("joint-two", []Author{old, guest}, SeriesDeepDives, StatusPublished)
	three := story("guest-three", []Author{guest}, SeriesBitcoinCore, StatusPublished)
	draft := story("secret-draft", []Author{{Name: "Secret Author"}}, SeriesArticles, StatusDraft)
	scheduled := story("secret-scheduled", []Author{tuma}, SeriesArticles, StatusScheduled)
	digest := story("secret-digest", []Author{tuma}, SeriesArticles, StatusPublished)
	digest.Kind = KindDigest
	server := NewServer(ServerConfig{BaseURL: "http://insider.test", DemoMode: true}, NewMemoryStore(one, two, three, draft, scheduled, digest), log.New(io.Discard, "", 0))
	for _, test := range []struct {
		path         string
		want, absent []string
	}{
		{"/authors", []string{`href="/authors/tumabitcoiner"`, "2 stories", "Guest"}, nil},
		{"/authors/tumabitcoiner", []string{"Title core-one", "Title joint-two", "2 stories"}, []string{"Title guest-three"}},
		{"/authors/old-tuma?section=deep-dives", []string{"Title joint-two", "1 story"}, []string{"Title core-one", "Title guest-three"}},
		{"/authors/" + profileAuthorID, []string{"Title core-one", "Title joint-two"}, []string{"Title guest-three"}},
		{"/search", []string{"This Week in Bitcoin Core", "Deep dives"}, []string{"Last Week in Bitcoin"}},
		{"/search?section=bitcoin-core", []string{"Title core-one", "Title guest-three"}, []string{"Title joint-two"}},
		{authorArchiveURL(guest), []string{"Title joint-two", "Title guest-three"}, []string{"Title core-one"}},
	} {
		t.Run(test.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			server.Routes().ServeHTTP(w, httptest.NewRequest("GET", test.path, nil))
			if w.Code != 200 {
				t.Fatalf("status = %d: %s", w.Code, w.Body.String())
			}
			body := w.Body.String()
			for _, text := range test.want {
				if !strings.Contains(body, text) {
					t.Errorf("missing %q", text)
				}
			}
			for _, text := range append(test.absent, "secret-draft", "secret-scheduled", "secret-digest", "Secret Author", "Private complete manuscript") {
				if strings.Contains(body, text) {
					t.Errorf("exposed %q", text)
				}
			}
		})
	}
	for _, path := range []string{"/authors/missing", "/sections/missing", "/archive?section=missing", "/archive?page=999999999"} {
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Errorf("%s status = %d", path, w.Code)
		}
	}
}

func TestAuthorArchiveRefreshesIdentityAndPaginates(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, publicAuthorJSON("Tuma", "/avatar.jpg"))
	}))
	defer provider.Close()
	var publications []*Publication
	for i := range 26 {
		p := testPublication()
		p.ID, p.Slug = fmt.Sprintf("story-%02d", i), fmt.Sprintf("story-%02d", i)
		p.Authors = []Author{{PersonID: profileAuthorID, PublicID: "old-tuma", Name: "Saved name"}}
		p.Series = SeriesDeepDives
		publications = append(publications, p)
	}
	server := profileTestServer(provider.URL, NewMemoryStore(publications...))
	for _, page := range []struct {
		path  string
		count int
		link  string
	}{
		{"/authors/tuma?section=deep-dives", 24, `/authors/tuma?page=2&amp;section=deep-dives`},
		{"/authors/tuma?section=deep-dives&page=2", 2, `/authors/tuma?section=deep-dives`},
	} {
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, httptest.NewRequest("GET", page.path, nil))
		body := w.Body.String()
		if w.Code != 200 || strings.Count(body, `class="archive-story"`) != page.count || !strings.Contains(body, page.link) || !strings.Contains(body, `src="`+provider.URL+`/avatar.jpg"`) {
			t.Fatalf("pagination or current profile missing: %d, %s", w.Code, body)
		}
	}
	saved, _ := server.store.GetByID(context.Background(), publications[0].ID)
	if saved.Authors[0].PublicID != "old-tuma" {
		t.Fatal("archive changed stored byline")
	}
}
