package insider

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/image/font"
)

func socialFixture(t *testing.T, kind ContentKind) (*Server, *MemoryStore, *Publication) {
	t.Helper()
	p := testPublication()
	p.Kind = kind
	p.Slug = "inside-bitcoin"
	p.CoverURL = ""
	p.Destinations = []Destination{DestinationWeb}
	p.Title = "Bitcoin’s next chapter: builders & breakthroughs"
	p.Dek = "Technical reporting from the people building Bitcoin."
	if kind == KindVideo {
		p.Media = &Media{URL: "https://private.example/video.mp4", MIMEType: "video/mp4", Bytes: 20, Duration: time.Minute * 42}
	}
	if kind == KindArticle || kind == KindPost {
		p.Media = nil
	}
	store := NewMemoryStore()
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", DemoMode: true}, store, log.New(io.Discard, "", 0))
	return server, store, p
}

func socialGet(server *Server, path string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest("GET", path, nil))
	return response
}

func TestSocialCardsPublishedMetadataAndImages(t *testing.T) {
	for _, kind := range []ContentKind{KindArticle, KindPost, KindVideo, KindPodcast} {
		t.Run(string(kind), func(t *testing.T) {
			server, _, p := socialFixture(t, kind)
			for _, access := range []AccessLevel{AccessPublic, AccessMembers} {
				p.Access = access
				if err := server.store.Save(context.Background(), p); err != nil {
					t.Fatal(err)
				}
				page := socialGet(server, "/p/"+p.Slug)
				for _, want := range []string{`property="og:image"`, `name="twitter:card" content="summary_large_image"`, `property="og:image:width" content="1200"`, `property="og:image:height" content="630"`, `property="og:url" content="https://insider.example/p/inside-bitcoin"`, "builders &amp; breakthroughs"} {
					if page.Code != 200 || !strings.Contains(page.Body.String(), want) {
						t.Fatalf("missing %s in status %d", want, page.Code)
					}
				}
				if access == AccessMembers && p.Media != nil && strings.Contains(page.Body.String(), p.Media.URL) {
					t.Fatal("protected media URL leaked")
				}
				meta := server.socialMetadata(p)
				imageURL := strings.TrimPrefix(meta.Image, server.config.BaseURL)
				response := socialGet(server, imageURL)
				decoded, err := jpeg.Decode(bytes.NewReader(response.Body.Bytes()))
				if response.Code != 200 || response.Header().Get("Content-Type") != "image/jpeg" || err != nil || decoded.Bounds().Dx() != 1200 || decoded.Bounds().Dy() != 630 {
					t.Fatalf("invalid social image: status=%d err=%v", response.Code, err)
				}
				request := httptest.NewRequest("GET", imageURL, nil)
				request.Header.Set("If-None-Match", response.Header().Get("ETag"))
				cached := httptest.NewRecorder()
				server.Routes().ServeHTTP(cached, request)
				if cached.Code != 304 || cached.Body.Len() != 0 {
					t.Fatal("conditional image response failed")
				}
				head := httptest.NewRecorder()
				server.Routes().ServeHTTP(head, httptest.NewRequest("HEAD", imageURL, nil))
				if head.Code != 200 || head.Body.Len() != 0 {
					t.Fatal("image HEAD failed")
				}
			}
		})
	}
}

func TestSocialCardsPrivacyAndInvalidation(t *testing.T) {
	server, store, p := socialFixture(t, KindArticle)
	published := time.Date(2026, time.November, 16, 18, 0, 0, 0, time.UTC)
	p.PublishedAt = &published
	if server.socialData(p).Date != "16 NOV 2026" {
		t.Fatal("card date lost its publication month")
	}
	before := server.socialMetadata(p).Image
	p.PendingRevision = clonePublication(p)
	p.PendingRevision.Title = "PRIVATE PROPOSAL"
	p.Markdown = "UNPUBLISHED SOURCE"
	p.Contributors = []Author{{PersonID: "contributor"}}
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if server.socialMetadata(p).Image != before {
		t.Fatal("private revision changed public image")
	}
	for _, role := range []string{"insider-contributor", "insider-reporter"} {
		editor := editorialRequest(t, server, editorialUser("contributor", role), "GET", "/studio/articles/"+p.ID+"/edit", nil)
		if editor.Code != 200 || !strings.Contains(editor.Body.String(), `alt="Link preview for PRIVATE PROPOSAL"`) || !strings.Contains(editor.Body.String(), "</html>") {
			t.Fatal("saved link preview did not render in the editor")
		}
		preview := editorialRequest(t, server, editorialUser("contributor", role), "GET", "/studio/articles/"+p.ID+"/social.jpg", nil)
		if preview.Code != 200 || preview.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("private preview: %d", preview.Code)
		}
	}
	denied := editorialRequest(t, server, editorialUser("outsider", "insider-contributor"), "GET", "/studio/articles/"+p.ID+"/social.jpg", nil)
	if denied.Code != 404 {
		t.Fatalf("unassigned contributor read preview: %d", denied.Code)
	}
	if response := socialGet(server, "/studio/articles/"+p.ID+"/social.jpg"); response.Code == 200 {
		t.Fatal("anonymous preview allowed")
	}
	p.Title = "The approved new headline"
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if server.socialMetadata(p).Image == before {
		t.Fatal("headline did not change card version")
	}
	if response := socialGet(server, strings.TrimPrefix(before, server.config.BaseURL)); response.Code != 307 {
		t.Fatal("stale version was cached as current")
	}
	path := "/p/" + p.Slug + "/social.jpg"
	if socialGet(server, path).Code != 200 {
		t.Fatal("published image missing")
	}
	for _, status := range []PublicationStatus{StatusDraft, StatusReview, StatusScheduled} {
		p.Status = status
		if err := store.Save(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		if response := socialGet(server, path); response.Code != 404 || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unpublished image exposed after caching: %d", response.Code)
		}
	}
}

func TestSocialCoverLimitsAndNetworkBoundaries(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "::1", "fc00::1", "100.64.0.1", "0.1.2.3"} {
		if publicSocialIP(net.ParseIP(address)) {
			t.Fatalf("allowed private address %s", address)
		}
	}
	for _, raw := range []string{"file:///etc/passwd", "http://user:pass@example.com/a.jpg", "http://example.com:8080/a.jpg"} {
		target, _ := url.Parse(raw)
		if validSocialImageURL(target) {
			t.Fatalf("allowed URL %s", raw)
		}
	}
	called := false
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true; w.WriteHeader(200) }))
	defer trap.Close()
	if response, err := newSocialImageClient().Get(trap.URL); err == nil {
		response.Body.Close()
		t.Fatal("connected to loopback cover host")
	}
	if called {
		t.Fatal("private service received image request")
	}
	if _, err := decodeSocialImage(bytes.NewReader(make([]byte, socialImageLimit+1))); err == nil {
		t.Fatal("oversized image accepted")
	}
	// A valid JPEG header with excessive dimensions must be rejected before
	// the decoder can allocate the full raster.
	var huge bytes.Buffer
	if err := jpeg.Encode(&huge, image.NewGray(image.Rect(0, 0, 8193, 1)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeSocialImage(bytes.NewReader(huge.Bytes())); err == nil {
		t.Fatal("excessive pixel dimensions accepted")
	}
	server, _, _ := socialFixture(t, KindArticle)
	data := server.socialData(nil)
	data.Cover = "file:///etc/passwd"
	entry, err := server.cachedSocialCard(context.Background(), data, false)
	if err != nil || len(entry.JPEG) == 0 || !entry.Retry {
		t.Fatal("unavailable cover did not produce a retryable fallback", err)
	}
}

func TestSocialHeadlineWrapping(t *testing.T) {
	fonts, err := loadSocialFonts()
	if err != nil {
		t.Fatal(err)
	}
	c := &socialCanvas{image.NewRGBA(image.Rect(0, 0, 1200, 630)), fonts}
	for _, title := range []string{"Why Bitcoin matters", strings.Repeat("a", 350), strings.Repeat("Café — Bitcoin’s policy & privacy. ", 15)} {
		size, lines := c.headline(title, 655, 277)
		face := c.face(fonts.bold, size)
		if size < 38 || len(lines) > 6 {
			t.Fatalf("unreadable title: size=%f lines=%d", size, len(lines))
		}
		for _, line := range lines {
			if font.MeasureString(face, line).Ceil() > 655 {
				t.Fatal("title escaped its column")
			}
		}
		face.Close()
	}
}

type socialTestTransport func(*http.Request) (*http.Response, error)

func (transport socialTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestSocialCacheCoalescesConcurrentRenders(t *testing.T) {
	server, _, p := socialFixture(t, KindArticle)
	p.CoverURL = "https://art.example/cover.jpg"
	var cover bytes.Buffer
	if err := jpeg.Encode(&cover, image.NewRGBA(image.Rect(0, 0, 40, 40)), nil); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server.socialCards.client.Transport = socialTestTransport(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(cover.Bytes())), Header: make(http.Header)}, nil
	})
	var wait sync.WaitGroup
	for i := 0; i < 24; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			entry, err := server.cachedSocialCard(context.Background(), server.socialData(p), false)
			if err != nil || entry.Retry || len(entry.JPEG) == 0 {
				t.Errorf("concurrent image failed: %v", err)
			}
		}()
	}
	wait.Wait()
	if requests.Load() != 1 {
		t.Fatalf("cover fetched %d times for one card", requests.Load())
	}
}

// Opt-in local gallery. Synthetic publications, no delivery workers or login.
func TestSocialCardGallery(t *testing.T) {
	if os.Getenv("SOCIAL_CARD_PREVIEW") != "1" {
		t.Skip("local preview only")
	}
	server, store, _ := socialFixture(t, KindArticle)
	server.config.BaseURL = "http://127.0.0.1:8125"
	assets, err := NewLocalAssetStorage(t.TempDir(), server.config.BaseURL+"/media")
	if err != nil {
		t.Fatal(err)
	}
	server.assets = assets
	if path := os.Getenv("SOCIAL_PREVIEW_COVER"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(assets.root, "cover.jpg"), data, 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		art := image.NewRGBA(image.Rect(0, 0, 600, 600))
		for y := 0; y < 600; y++ {
			for x := 0; x < 600; x++ {
				art.Set(x, y, color.RGBA{uint8(20 + x/4), uint8(35 + y/4), 70, 255})
			}
		}
		var out bytes.Buffer
		jpeg.Encode(&out, art, nil)
		os.WriteFile(filepath.Join(assets.root, "cover.jpg"), out.Bytes(), 0600)
	}
	titles := []string{"The next chapter of Bitcoin is being built right now.", "What it takes to build a better Bitcoin wallet.", "The people behind the protocol.", "Good software starts with better questions."}
	var cards strings.Builder
	for i, kind := range []ContentKind{KindArticle, KindVideo, KindPodcast, KindPost} {
		_, _, p := socialFixture(t, kind)
		p.ID = ""
		p.Slug = "preview-" + string(kind)
		p.Title = titles[i]
		p.Authors = []Author{{PersonID: "demo", Name: "Insider editorial desk"}}
		p.Series = SeriesDeepDives
		if kind == KindVideo {
			p.CoverURL = "/media/cover.jpg"
			p.Series = SeriesFridayShow
		}
		if kind == KindPodcast {
			p.Series = SeriesPodcasts
		}
		if err := store.Save(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&cards, `<figure><figcaption>%s</figcaption><a href="/p/%s"><img src="%s" width="1200" height="630" alt="%s preview"></a></figure>`, socialKindLabel(kind), p.Slug, server.socialMetadata(p).Image, kind)
	}
	fmt.Fprintf(&cards, `<figure><figcaption>Homepage</figcaption><img src="%s" width="1200" height="630" alt="Homepage preview"></figure>`, server.socialMetadata(nil).Image)
	_, _, long := socialFixture(t, KindArticle)
	long.ID, long.Slug, long.Title = "", "long-headline", "What Bitcoin developers need to know about the next generation of privacy, payments, and the software that connects them."
	long.CoverURL = "/media/cover.jpg"
	long.Series = SeriesDeepDives
	if err := store.Save(context.Background(), long); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&cards, `<figure><figcaption>Long headline + cover</figcaption><img src="%s" width="1200" height="630" alt="Long headline preview"></figure>`, server.socialMetadata(long).Image)
	routes := server.Routes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><html><head><title>Insider link previews</title><meta name="viewport" content="width=device-width,initial-scale=1"><style>body{background:#171716;color:#f5f1e8;font:16px system-ui;margin:0;padding:32px}main{max-width:1200px;margin:auto}h1{font-size:32px}p{color:#aaa}section{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:28px}figure{margin:0}figcaption{text-transform:uppercase;font:12px monospace;letter-spacing:.14em;margin-bottom:10px;color:#ff6719}img{width:100%%;height:auto;border:1px solid #444;box-sizing:border-box}@media(max-width:700px){section{grid-template-columns:1fr}}</style></head><body><main><h1>One publication. Every format.</h1><p>bitcoin++ Insider Edition · Link preview design study</p><section>%s</section></main></body></html>`, cards.String())
			return
		}
		routes.ServeHTTP(w, r)
	})
	t.Log("Preview gallery: http://127.0.0.1:8125/preview")
	t.Fatal(http.ListenAndServe("127.0.0.1:8125", handler))
}
