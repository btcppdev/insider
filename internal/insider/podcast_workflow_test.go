package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"image"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPodcastShowPersistenceAndPermissions(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			ctx := context.Background()
			editor := editorialUser("editor", "insider-editor")
			show, err := store.PodcastShow(ctx)
			if err != nil {
				t.Fatal(err)
			}
			show.OwnerEmail = "podcast@example.com"
			show.AppleURL = "https://podcasts.apple.com/us/podcast/test/id123"
			show.SpotifyURL = "https://open.spotify.com/show/123"
			if err = store.SavePodcastShow(ctx, &show, editorialUser("reporter", "insider-reporter"), 0); !errors.Is(err, ErrEditorialForbidden) {
				t.Fatalf("reporter changed show: %v", err)
			}
			if err = store.SavePodcastShow(ctx, &show, editor, 0); err != nil {
				t.Fatal(err)
			}
			if err = store.SavePodcastShow(ctx, &show, editor, 0); !errors.Is(err, ErrEditorialConflict) {
				t.Fatalf("stale save: %v", err)
			}
			loaded, err := store.PodcastShow(ctx)
			if err != nil || loaded.OwnerEmail != show.OwnerEmail || loaded.Version != 1 || loaded.UpdatedBy != "editor" {
				t.Fatalf("settings not persisted: %+v %v", loaded, err)
			}
			p := testPublication()
			p.ID = ""
			p.Slug = "workflow-episode"
			p.Authors = []Author{editor.Author}
			p.Podcast = PodcastEpisode{Type: "trailer", Episode: 2, Season: 1, Explicit: true}
			if err = store.SaveEditorial(ctx, p, editor, time.Time{}); err != nil {
				t.Fatal(err)
			}
			got, err := store.GetByID(ctx, p.ID)
			if err != nil || got.Podcast != p.Podcast {
				t.Fatalf("episode metadata lost: %+v %v", got, err)
			}
			got.PodcastGUID = "changed-identity"
			if err = store.SaveEditorial(ctx, got, editor, got.UpdatedAt); err == nil {
				t.Fatal("published GUID changed")
			}
			server := NewServer(ServerConfig{BaseURL: "https://insider.example"}, store, log.New(io.Discard, "", 0))
			response := socialGet(server, "/podcast/feed.xml")
			if response.Code != 200 || !strings.Contains(response.Body.String(), "podcast@example.com") || !strings.Contains(response.Body.String(), "<itunes:episodeType>trailer</itunes:episodeType>") {
				t.Fatalf("feed lost stored settings: %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestPodcastFeedMetadataAndReleaseBoundaries(t *testing.T) {
	p := testPublication()
	p.Podcast = PodcastEpisode{Type: "bonus", Episode: 4, Season: 2, Explicit: true}
	p.Title = "A & B <episode>"
	show := defaultPodcastShow()
	show.OwnerEmail = "audio@example.com"
	show.Description = "Builders & conversations"
	protected := clonePublication(p)
	protected.ID = "protected"
	protected.Media.URL = "https://private.example/hidden.mp3"
	protected.Access = AccessMembers
	draft := clonePublication(p)
	draft.ID = "draft"
	draft.Status = StatusDraft
	future := clonePublication(p)
	future.ID = "future"
	at := time.Now().Add(time.Hour)
	future.PublishedAt = &at
	duplicate := clonePublication(p)
	duplicate.ID = "duplicate"
	duplicate.Title = "Later duplicate must not replace the original"
	later := p.PublishedAt.Add(time.Minute)
	duplicate.PublishedAt = &later
	data, err := PodcastFeed([]*Publication{p, protected, draft, future, duplicate}, "https://insider.example", "https://insider.example/podcast/artwork.jpg", show)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Channel struct {
			Items []struct {
				Title string `xml:"title"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err = xml.Unmarshal(data, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Channel.Items) != 1 || parsed.Channel.Items[0].Title != p.Title {
		t.Fatalf("wrong feed entries: %s", data)
	}
	for _, value := range []string{`<itunes:author>bitcoin++</itunes:author>`, `<itunes:category text="Technology">`, `<itunes:email>audio@example.com</itunes:email>`, `<itunes:episode>4</itunes:episode>`, `<itunes:season>2</itunes:season>`, `<itunes:episodeType>bonus</itunes:episodeType>`, `<itunes:explicit>true</itunes:explicit>`, `rel="self"`} {
		if !strings.Contains(string(data), value) {
			t.Errorf("missing %s", value)
		}
	}
	if strings.Contains(string(data), protected.Media.URL) {
		t.Fatal("protected audio leaked")
	}
}

func TestPodcastDraftAndEditorWorkflow(t *testing.T) {
	p := testPublication()
	p.Status = StatusDraft
	p.PublishedAt = nil
	p.Media = nil
	if err := p.Validate(); err != nil {
		t.Fatalf("unfinished draft rejected: %v", err)
	}
	p.Status = StatusScheduled
	if err := p.Validate(); err == nil {
		t.Fatal("scheduled without audio")
	}
	p.Status = StatusDraft
	p.Media = &Media{URL: "https://example.com/image.jpg", MIMEType: "image/jpeg", Bytes: 40}
	if err := p.Validate(); err == nil {
		t.Fatal("non-audio accepted")
	}
	s := NewServer(ServerConfig{BaseURL: "https://insider.example", DemoMode: true}, NewMemoryStore(), log.New(io.Discard, "", 0))
	editor := editorialUser("editor", "insider-editor")
	values := url.Values{"title": {"New episode"}, "kind": {"podcast"}, "access": {"public"}, "series": {"podcasts"}, "markdown": {"Show notes"}, "media_type": {"audio/mpeg"}, "podcast_fields": {"1"}, "podcast_type": {"trailer"}, "podcast_episode": {"1"}, "podcast_explicit": {"1"}}
	r := httptest.NewRequest("POST", "/studio/articles", strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	draft, err := s.publicationFromForm(r, nil, editor)
	if err != nil || draft.Media != nil || draft.Podcast.Type != "trailer" || !draft.Podcast.Explicit {
		t.Fatalf("new episode form: %+v %v", draft, err)
	}
	for _, role := range []string{"insider-editor", "insider-reporter", "insider-contributor"} {
		response := editorialRequest(t, s, editorialUser("person", role), "GET", "/studio/podcasts", nil)
		if role == "insider-contributor" {
			if response.Code != 403 {
				t.Fatalf("contributor access: %d", response.Code)
			}
			continue
		}
		if response.Code != 200 || !strings.Contains(response.Body.String(), `class="studio-sidebar"`) {
			t.Fatalf("desk: %d %s", response.Code, response.Body.String())
		}
		if strings.Contains(response.Body.String(), `name="owner_email"`) != (role == "insider-editor") {
			t.Fatal("show settings exposed to wrong role")
		}
	}
	response := editorialRequest(t, s, editor, "GET", "/studio/articles/new?kind=podcast", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `name="podcast_type"`) {
		t.Fatalf("new editor: %d %s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Header().Get("Content-Security-Policy"), "media-src 'self' https: blob:") {
		t.Fatal("browser cannot read uploaded audio duration")
	}
}

func TestPodcastAPISettingsAndEpisodes(t *testing.T) {
	s, _ := newAPITestServer(t, NewMemoryStore())
	show := defaultPodcastShow()
	show.OwnerEmail = "podcast@example.com"
	body, _ := json.Marshal(map[string]any{"version": 0, "show": show})
	for _, token := range []string{"reporter", "read-only", "contributor", "reader"} {
		w := apiTestRequest(t, s, token, "PATCH", "/api/v1/podcast", string(body), "")
		if w.Code != 403 {
			t.Fatalf("%s updated settings: %d", token, w.Code)
		}
	}
	w := apiTestRequest(t, s, "editor", "PATCH", "/api/v1/podcast", string(body), "")
	if w.Code != 200 {
		t.Fatalf("save: %d %s", w.Code, w.Body.String())
	}
	w = apiTestRequest(t, s, "editor", "PATCH", "/api/v1/podcast", string(body), "")
	if w.Code != 409 {
		t.Fatalf("stale: %d %s", w.Code, w.Body.String())
	}
	w = apiTestRequest(t, s, "reporter", "POST", "/api/v1/publications", `{"title":"Podcast draft","kind":"podcast","series":"podcasts","podcast":{"type":"trailer","episode":1,"explicit":true}}`, "")
	p := apiTestData(t, w, 201)
	if p.Podcast.Type != "trailer" || p.Media != nil {
		t.Fatalf("metadata: %+v", p)
	}
	w = apiTestRequest(t, s, "reporter", "GET", "/api/v1/publications/"+p.ID+"/readiness", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "attach episode audio") {
		t.Fatalf("readiness: %s", w.Body.String())
	}
	w = apiTestRequest(t, s, "reporter", "GET", "/api/v1/publications/"+p.ID+"/source.md", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `podcast: {"type":"trailer"`) {
		t.Fatalf("export: %s", w.Body.String())
	}
}

type podcastTestTransport func(*http.Request) (*http.Response, error)

func (f podcastTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPodcastHostingChecks(t *testing.T) {
	art, err := podcastArtwork()
	if err != nil {
		t.Fatal(err)
	}
	rangeOK := true
	client := &http.Client{Transport: podcastTestTransport(func(r *http.Request) (*http.Response, error) {
		h := make(http.Header)
		status := 200
		var data []byte
		length := int64(42)
		if r.URL.Path == "/art.jpg" {
			data = art
			length = int64(len(data))
		} else {
			h.Set("Content-Type", "audio/mpeg")
			if r.Method == "GET" {
				if rangeOK {
					status = 206
					h.Set("Content-Range", "bytes 0-0/42")
				}
				data = []byte{1}
				length = 1
				if r.Header.Get("Range") != "bytes=0-0" {
					t.Error("range missing")
				}
			}
		}
		return &http.Response{StatusCode: status, Header: h, ContentLength: length, Body: io.NopCloser(bytes.NewReader(data))}, nil
	})}
	ctx := context.Background()
	if err = checkPodcastArtwork(ctx, client, "https://cdn.example/art.jpg"); err != nil {
		t.Fatal(err)
	}
	m := &Media{URL: "https://cdn.example/episode.mp3", MIMEType: "audio/mpeg", Bytes: 42}
	if err = checkPodcastAudio(ctx, client, m); err != nil {
		t.Fatal(err)
	}
	rangeOK = false
	if err = checkPodcastAudio(ctx, client, m); err == nil {
		t.Fatal("host without range support accepted")
	}
	m.Bytes = 43
	if err = checkPodcastAudio(ctx, client, m); err == nil {
		t.Fatal("wrong size accepted")
	}
	for _, raw := range []string{"http://cdn.example/a.mp3", "https://user:pass@cdn.example/a.mp3", "https://127.0.0.1/a.mp3", "https://169.254.169.254/a.mp3"} {
		if publicPodcastURL(raw) {
			t.Errorf("unsafe URL accepted: %s", raw)
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 1400, 1400)))
	client.Transport = podcastTestTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(buf.Bytes()))}, nil
	})
	if err = checkPodcastArtwork(ctx, client, "https://cdn.example/art.png"); err == nil {
		t.Fatal("transparent artwork accepted")
	}
	w := httptest.NewRecorder()
	s := NewServer(ServerConfig{}, NewMemoryStore(), log.New(io.Discard, "", 0))
	s.Routes().ServeHTTP(w, httptest.NewRequest("HEAD", "/podcast/artwork.jpg", nil))
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("artwork HEAD: %d", w.Code)
	}
}
