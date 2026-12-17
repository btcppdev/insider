package insider

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestImportedCoverOmitsOnlyMatchingFirstImage(t *testing.T) {
	const cover = "https://media.insider.btcpp.dev/insider/substack/archive/cover.jpg"
	for _, test := range []struct {
		name, markdown, cover string
		wantCount             int
		keep                  string
	}{
		{"linked image", "Introduction.\n\n[![Cover](" + cover + ")](" + cover + ")\n\nPhoto: Tuma.\n\n![Diagram](https://example.test/diagram.jpg)", cover, 1, "Photo: Tuma."},
		{"later repeat preserved", "![Cover](" + cover + ")\n\nLater discussion.\n\n![Repeat](" + cover + ")", cover, 1, "Later discussion."},
		{"inline caption", "Credit: ![Cover](" + cover + ") Tuma", cover, 0, "Tuma"},
		{"different opening image", "![Diagram](https://example.test/diagram.jpg)\n\n![Cover](" + cover + ")", cover, 2, "diagram.jpg"},
		{"ordinary article", "![Cover](https://example.test/cover.jpg)", "https://example.test/cover.jpg", 1, "cover.jpg"},
		{"no header", "![Cover](" + cover + ")", "", 1, "cover.jpg"},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := omitImportedCoverDuplicate(string(RenderMarkdown(test.markdown)), test.cover)
			if strings.Count(body, "<img ") != test.wantCount || !strings.Contains(body, test.keep) || strings.Contains(body, "<p></p>") || strings.Contains(body, `target="_blank"></a>`) {
				t.Fatalf("unexpected body: %s", body)
			}
		})
	}
}

func TestImportedCoverReaderViewPreservesCanonicalSource(t *testing.T) {
	p := testPublication()
	p.CoverURL = "https://media.insider.btcpp.dev/insider/substack/archive/cover.jpg"
	p.Markdown = "Introduction.\n\n![Cover](" + p.CoverURL + ")\n\nPhoto credit retained."
	p.HTML = string(RenderMarkdown(p.Markdown))
	p.Access = AccessPublic
	store := NewMemoryStore(p)
	server := profileTestServer("", store)
	w := httptest.NewRecorder()
	server.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
	if w.Code != 200 || strings.Count(w.Body.String(), `src="`+p.CoverURL+`"`) != 1 || !strings.Contains(w.Body.String(), "Photo credit retained.") {
		t.Fatalf("reader view not deduplicated: %d", w.Code)
	}
	after, _ := store.GetByID(context.Background(), p.ID)
	if after.Markdown != p.Markdown || after.HTML != p.HTML {
		t.Fatal("reader rendering changed canonical source")
	}
}
