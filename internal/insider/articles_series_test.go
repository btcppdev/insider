package insider

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
)

func testArticlesSeries(t *testing.T, store Store) {
	t.Helper()
	server, _ := newAPITestServer(t, store)
	view, version := apiTestCreate(t, server, "editor", "A standalone article")
	if view.Kind != KindArticle || view.Series != SeriesArticles || len(view.EmailStreams) != 0 {
		t.Fatalf("unexpected standalone article defaults: kind=%s series=%s streams=%v", view.Kind, view.Series, view.EmailStreams)
	}
	path := "/api/v1/publications/" + view.ID
	w := apiTestRequest(t, server, "editor", "PATCH", path, `{"series":"deep-dives"}`, version)
	if got := apiTestData(t, w, 200); got.Series != SeriesDeepDives {
		t.Fatal("existing series was lost")
	}
	w = apiTestRequest(t, server, "editor", "PATCH", path, `{"series":"articles"}`, w.Header().Get("ETag"))
	if got := apiTestData(t, w, 200); got.Series != SeriesArticles {
		t.Fatal("standalone category was not saved")
	}
	p, err := store.GetByID(context.Background(), view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Series.NewsletterStream() != "" || len(p.EmailStreams) != 0 {
		t.Fatal("Articles acquired an implicit newsletter audience")
	}
	owner := editorialUser("editor", "insider-editor")
	template := &PublicationTemplate{Name: "Standalone article", Content: templateContent(p)}
	if err := store.SavePublicationTemplate(context.Background(), template, owner, 0); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.PublicationTemplate(context.Background(), template.ID)
	if err != nil || loaded.Content.Series != SeriesArticles {
		t.Fatal("template did not retain the article category", err)
	}
	page := editorialRequest(t, server, owner, "GET", "/studio/articles/new", nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `value="articles" selected>Articles</option>`) {
		t.Fatal("new article editor did not select Articles", page.Code)
	}
}

func TestArticlesSeriesMemory(t *testing.T)   { testArticlesSeries(t, NewMemoryStore()) }
func TestArticlesSeriesPostgres(t *testing.T) { testArticlesSeries(t, sessionTestStore(t)) }

func TestStandaloneSubscriberPreviewNamesItsNewsletter(t *testing.T) {
	p := testPublication()
	p.Kind, p.Series, p.Access = KindArticle, SeriesArticles, AccessSubscribers
	server := NewServer(ServerConfig{BaseURL: "http://example.test"}, NewMemoryStore(p), log.New(io.Discard, "", 0))
	w := httptest.NewRecorder()
	server.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `name="stream" value="insider.last-week-in-bitcoin"`) || !strings.Contains(w.Body.String(), "Subscribe to Last Week in Bitcoin") {
		t.Fatal("standalone preview offered an invalid or mislabeled newsletter", w.Code)
	}
	if strings.Contains(w.Body.String(), "Subscribe to Articles") {
		t.Fatal("standalone category was presented as an email subscription")
	}
}
