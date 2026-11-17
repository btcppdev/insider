package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func youtubeTestConfig() YouTubeConfig {
	return YouTubeConfig{ClientID: "insider-client", ClientSecret: "test-secret", ChannelID: "UC" + strings.Repeat("a", 22), TokenKey: strings.Repeat("k", 32)}
}

func TestYouTubeConfigurationBeforeAuthorization(t *testing.T) {
	channel := "UCF4YS7LRclskSykUg8AwowA"
	for _, test := range []struct {
		name           string
		config         YouTubeConfig
		valid, enabled bool
	}{
		{"unset", YouTubeConfig{}, true, false},
		{"channel pinned", YouTubeConfig{ChannelID: channel}, true, false},
		{"handle is not an ID", YouTubeConfig{ChannelID: "@btc_insider"}, false, false},
		{"partial credentials", YouTubeConfig{ChannelID: channel, ClientID: "client"}, false, false},
		{"missing channel", YouTubeConfig{ClientID: "client", ClientSecret: "secret", TokenKey: strings.Repeat("k", 32)}, false, false},
		{"ready", YouTubeConfig{ChannelID: channel, ClientID: "client", ClientSecret: "secret", TokenKey: strings.Repeat("k", 32)}, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := test.config.Validate(); (err == nil) != test.valid {
				t.Fatalf("Validate() = %v, want valid=%v", err, test.valid)
			}
			if test.config.Enabled() != test.enabled {
				t.Fatalf("Enabled() = %v, want %v", test.config.Enabled(), test.enabled)
			}
		})
	}
}

type fakeYouTube struct {
	mu                                  sync.Mutex
	channel                             string
	sessions, chunks, checks, publishes int
	uploaded, published, loseResponse   bool
	keepPrivate, expired                bool
	offset                              int64
	processingPolls                     int
	base                                string
}

func (f *fakeYouTube) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/token":
		json.NewEncoder(w).Encode(map[string]any{"access_token": "access-fixture", "refresh_token": "refresh-fixture", "expires_in": 3600})
	case r.URL.Path == "/youtube/v3/channels":
		fmt.Fprintf(w, `{"items":[{"id":%q,"snippet":{"title":"Insider Edition"}}]}`, f.channel)
	case r.URL.Path == "/upload/youtube/v3/videos" && r.Method == "POST":
		f.sessions++
		w.Header().Set("Location", f.base+"/upload/youtube/v3/videos?upload_id=fixture")
		w.WriteHeader(200)
	case r.URL.Path == "/upload/youtube/v3/videos" && r.Method == "PUT":
		if f.expired {
			w.WriteHeader(404)
			return
		}
		if !strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
			f.chunks++
			io.Copy(io.Discard, r.Body)
			var start, end, total int64
			if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil || start != f.offset {
				w.WriteHeader(400)
				return
			}
			f.offset = end + 1
			f.uploaded = f.offset == total
			if f.loseResponse {
				f.loseResponse = false
				connection, _, _ := w.(http.Hijacker).Hijack()
				connection.Close()
				return
			}
		} else {
			f.checks++
		}
		if f.uploaded {
			io.WriteString(w, `{"id":"abcdefghijk"}`)
		} else {
			if f.offset > 0 {
				w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", f.offset-1))
			}
			w.WriteHeader(308)
		}
	case r.URL.Path == "/youtube/v3/videos" && r.Method == "PUT":
		f.publishes++
		f.published = !f.keepPrivate
		io.WriteString(w, `{"id":"abcdefghijk","status":{"privacyStatus":"public"}}`)
	case r.URL.Path == "/youtube/v3/videos" && r.Method == "GET":
		privacy := "private"
		if f.published {
			privacy = "public"
		}
		processing, upload := "succeeded", "processed"
		if f.processingPolls > 0 {
			f.processingPolls--
			processing, upload = "processing", "uploaded"
		}
		fmt.Fprintf(w, `{"items":[{"status":{"privacyStatus":%q,"uploadStatus":%q},"processingDetails":{"processingStatus":%q}}]}`, privacy, upload, processing)
	default:
		http.NotFound(w, r)
	}
}
func youtubeFixture(t *testing.T) (*Server, *MemoryStore, *Publication, *fakeYouTube) {
	t.Helper()
	cfg := youtubeTestConfig()
	f := &fakeYouTube{channel: cfg.ChannelID}
	remote := httptest.NewServer(http.HandlerFunc(f.serve))
	f.base = remote.URL
	t.Cleanup(remote.Close)
	p := testPublication()
	p.ID = ""
	p.Kind = KindVideo
	p.Slug = "insider-video"
	p.Access = AccessPublic
	p.Status = StatusDraft
	p.PublishAt = nil
	p.PublishedAt = nil
	p.Destinations = []Destination{DestinationWeb, DestinationYouTube}
	p.Media = &Media{URL: "https://cdn.example/video.mp4", MIMEType: "video/mp4", Bytes: 32, Duration: time.Minute}
	store := NewMemoryStore()
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishNow(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "http://insider.example", YouTube: cfg, DemoMode: true}, store, log.New(io.Discard, "", 0))
	y := server.youtube
	y.apiBase = remote.URL
	y.tokenEndpoint = remote.URL + "/token"
	y.authEndpoint = remote.URL + "/authorize"
	y.ReadChunk = func(_ context.Context, u YouTubeUpload, offset, length int64) ([]byte, string, error) {
		return bytes.Repeat([]byte{1}, int(length)), `"fixture"`, nil
	}
	cipher, err := y.encryptToken("refresh-fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveYouTubeConnection(context.Background(), &YouTubeConnection{ChannelID: cfg.ChannelID, ChannelName: "Insider", RefreshCipher: cipher, ConnectedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return server, store, p, f
}
func youtubeTick(t *testing.T, server *Server, store Store, p *Publication) *Delivery {
	t.Helper()
	claimed, err := store.ClaimDeliveries(context.Background(), "youtube-test", time.Now().Add(time.Hour), 2*time.Minute, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range claimed {
		server.processDelivery(context.Background(), delivery)
	}
	deliveries, err := store.Deliveries(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range deliveries {
		if delivery.Destination == DestinationYouTube {
			return delivery
		}
	}
	t.Fatal("YouTube delivery missing")
	return nil
}

func TestYouTubeResumesAfterAmbiguousUploadAndWaitsForProcessing(t *testing.T) {
	server, store, p, f := youtubeFixture(t)
	f.loseResponse = true
	f.processingPolls = 10
	first := youtubeTick(t, server, store, p)
	if first.Status != DeliveryFailed {
		t.Fatalf("lost response status %s", first.Status)
	}
	var delivery *Delivery
	for i := 0; i < 16; i++ {
		delivery = youtubeTick(t, server, store, p)
		if delivery.Status == DeliveryPublished {
			break
		}
		if delivery.Status != DeliveryPending {
			t.Fatalf("unexpected upload status: %s %s", delivery.Status, delivery.LastError)
		}
	}
	if delivery.Status != DeliveryPublished || delivery.ExternalID != "abcdefghijk" {
		t.Fatalf("video not published: %#v", delivery)
	}
	if f.sessions != 1 || f.chunks != 1 || f.checks < 1 || f.publishes != 1 {
		t.Fatalf("duplicate upload or missing recovery: %#v", f)
	}
}

func TestYouTubeSeparatesChannelsAndRejectsChangedSource(t *testing.T) {
	t.Run("wrong channel", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		f.channel = "UC" + strings.Repeat("b", 22)
		delivery := youtubeTick(t, server, store, p)
		if delivery.Status != DeliveryFailed || f.sessions != 0 {
			t.Fatal("wrong channel received upload")
		}
	})
	t.Run("changed file", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		youtubeTick(t, server, store, p)
		p.Media.URL = "https://cdn.example/replacement.mp4"
		if err := store.Save(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		delivery := youtubeTick(t, server, store, p)
		if delivery.Status != DeliveryNeedsReview || f.sessions != 1 || f.publishes != 0 {
			t.Fatal("changed source silently published")
		}
	})
	t.Run("canceled", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		youtubeTick(t, server, store, p)
		if err := store.CancelDelivery(context.Background(), p.ID, DestinationYouTube); err != nil {
			t.Fatal(err)
		}
		delivery := youtubeTick(t, server, store, p)
		if delivery.Status != DeliveryCanceled || f.publishes != 0 {
			t.Fatal("canceled upload published")
		}
	})
}

func TestYouTubeChunkRecoveryAndPublicationReview(t *testing.T) {
	t.Run("multiple chunks", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		p.Media.Bytes = youtubeChunkBytes + 17
		if err := store.Save(context.Background(), p); err != nil {
			t.Fatal(err)
		}
		first := youtubeTick(t, server, store, p)
		if first.Status != DeliveryPending || !strings.HasPrefix(first.YouTubeProgress(), "Uploading") {
			t.Fatalf("missing upload progress: %#v", first)
		}
		// A new publisher instance must resume using the durable offset/session.
		previous := server.youtube
		restarted := &YouTubePublisher{Config: previous.Config, Store: store, ReadChunk: previous.ReadChunk, apiBase: previous.apiBase, tokenEndpoint: previous.tokenEndpoint}
		server.youtube, server.publisher.YouTube = restarted, restarted
		second := youtubeTick(t, server, store, p)
		if second.Status != DeliveryPending || second.YouTubeProgress() != "YouTube is processing the video" || f.offset != p.Media.Bytes || f.sessions != 1 || f.chunks != 2 || f.checks != 1 {
			t.Fatalf("chunk resume failed: %#v", second)
		}
	})
	t.Run("expired session", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		f.loseResponse = true
		youtubeTick(t, server, store, p)
		f.mu.Lock()
		f.expired = true
		f.mu.Unlock()
		d := youtubeTick(t, server, store, p)
		if d.Status != DeliveryNeedsReview || f.sessions != 1 || f.publishes != 0 {
			t.Fatal("expired upload was restarted")
		}
	})
	t.Run("visibility restricted", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		f.keepPrivate = true
		youtubeTick(t, server, store, p)
		youtubeTick(t, server, store, p)
		d := youtubeTick(t, server, store, p)
		if d.Status != DeliveryNeedsReview || f.publishes != 1 || d.ExternalID == "" {
			t.Fatal("private video reported as published")
		}
	})
	t.Run("canceled during source read", func(t *testing.T) {
		server, store, p, f := youtubeFixture(t)
		read := server.youtube.ReadChunk
		server.youtube.ReadChunk = func(ctx context.Context, u YouTubeUpload, offset, length int64) ([]byte, string, error) {
			if err := store.CancelDelivery(ctx, p.ID, DestinationYouTube); err != nil {
				t.Fatal(err)
			}
			return read(ctx, u, offset, length)
		}
		d := youtubeTick(t, server, store, p)
		if d.Status != DeliveryCanceled || f.sessions != 0 || f.chunks != 0 {
			t.Fatal("canceled worker uploaded source")
		}
	})
}

func TestYouTubeConnectionAuthorizationAndEncryption(t *testing.T) {
	server, store, _, f := youtubeFixture(t)
	store.SaveYouTubeConnection(context.Background(), nil)
	for _, role := range []string{"insider-reporter", "insider-contributor"} {
		response := editorialRequest(t, server, editorialUser("person", role), "POST", "/studio/youtube/connect", nil)
		if response.Code != 403 {
			t.Fatal("non-editor can connect YouTube")
		}
	}
	user := editorialUser("editor", "insider-editor")
	cookies := httptest.NewRecorder()
	server.sessions.Create(cookies, user)
	probe := httptest.NewRequest("GET", "/", nil)
	for _, cookie := range cookies.Result().Cookies() {
		probe.AddCookie(cookie)
	}
	_, csrf := server.sessions.Current(probe)
	connect := func() (*http.Cookie, url.Values) {
		r := httptest.NewRequest("POST", "/studio/youtube/connect", strings.NewReader(url.Values{"csrf": {csrf}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies.Result().Cookies() {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, r)
		target, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != 303 || target.Query().Get("code_challenge") == "" {
			t.Fatal("missing PKCE authorization", w.Code)
		}
		return w.Result().Cookies()[0], target.Query()
	}
	callback := func(cookie *http.Cookie, query url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/auth/youtube/callback?"+url.Values{"state": {query.Get("state")}, "code": {"fixture"}}.Encode(), nil)
		for _, c := range cookies.Result().Cookies() {
			r.AddCookie(c)
		}
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, r)
		return w
	}
	cookie, query := connect()
	f.channel = "UC" + strings.Repeat("b", 22)
	callback(cookie, query)
	if _, err := store.YouTubeConnection(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatal("wrong channel was saved")
	}
	f.channel = server.youtube.Config.ChannelID
	cookie, query = connect()
	response := callback(cookie, query)
	if response.Code != 303 {
		t.Fatal("authorization failed", response.Code)
	}
	c, err := store.YouTubeConnection(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(c.RefreshCipher, []byte("refresh-fixture")) {
		t.Fatal("refresh token stored in plaintext")
	}
	token, err := server.youtube.decryptToken(c.RefreshCipher)
	if err != nil || token != "refresh-fixture" {
		t.Fatal("encrypted token did not round trip")
	}
	if replay := callback(cookie, query); replay.Code != 400 {
		t.Fatal("OAuth state replay succeeded")
	}
	server.youtube.Config.ChannelID = "UC" + strings.Repeat("b", 22)
	if _, err := server.youtube.decryptToken(c.RefreshCipher); err == nil {
		t.Fatal("token was not bound to its channel")
	}
}

func TestYouTubeVideoValidationAndSourceIntegrity(t *testing.T) {
	_, _, p, _ := youtubeFixture(t)
	p.Access = AccessMembers
	if p.Validate() == nil {
		t.Fatal("member video allowed for YouTube")
	}
	p.Access = AccessPublic
	p.Media = nil
	p.Markdown = `[Watch](https://youtu.be/abcdefghijk "youtube-embed")`
	if p.Validate() == nil {
		t.Fatal("YouTube embedding accepted as source upload")
	}
	server, _, _, _ := youtubeFixture(t)
	assets, err := NewLocalAssetStorage(t.TempDir(), "http://insider.example/media")
	if err != nil {
		t.Fatal(err)
	}
	server.assets = assets
	path := filepath.Join(assets.root, "clip.mp4")
	if err := os.WriteFile(path, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	u := YouTubeUpload{MediaURL: "http://insider.example/media/clip.mp4", Bytes: 10}
	chunk, etag, err := server.youtubeSourceChunk(context.Background(), u, 3, 4)
	if err != nil || string(chunk) != "3456" || etag == "" {
		t.Fatal("source range failed", err)
	}
	u.SourceETag = `"different"`
	if _, _, err := server.youtubeSourceChunk(context.Background(), u, 0, 4); !errors.Is(err, errYouTubeReview) {
		t.Fatal("changed source accepted")
	}
	if server.youtube.validSession("https://attacker.example/upload/youtube/v3/videos") {
		t.Fatal("upload bearer token could leave Google")
	}
}

func TestPostgresYouTubeUploadPersistenceAndLease(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := openTestPostgres(t, ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	server, _, p, _ := youtubeFixture(t)
	p.ID = ""
	p.Slug = "postgres-youtube"
	if err = store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err = store.PublishNow(ctx, p); err != nil {
		t.Fatal(err)
	}
	cipher, _ := server.youtube.encryptToken("refresh-fixture")
	connection := &YouTubeConnection{ChannelID: server.youtube.Config.ChannelID, ChannelName: "Insider", RefreshCipher: cipher, ConnectedAt: time.Now()}
	if err = store.SaveYouTubeConnection(ctx, connection); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimDeliveries(ctx, "worker", time.Now(), time.Minute, 10)
	if err != nil || len(claimed) != 1 {
		t.Fatal("claim upload", err, len(claimed))
	}
	d := claimed[0]
	u, err := store.YouTubeUpload(ctx, d, YouTubeUpload{Key: d.IdempotencyKey, ChannelID: connection.ChannelID, Bytes: 32})
	if err != nil {
		t.Fatal(err)
	}
	u.SessionURL = "https://www.googleapis.com/upload/youtube/v3/videos?upload_id=persisted"
	u.Offset = 16
	if err = store.SaveYouTubeUpload(ctx, d, u); err != nil {
		t.Fatal(err)
	}
	other := &PostgresStore{pool: store.pool}
	loaded, err := other.YouTubeUpload(ctx, d, YouTubeUpload{Key: d.IdempotencyKey})
	if err != nil || loaded.SessionURL != u.SessionURL || loaded.Offset != 16 {
		t.Fatal("upload session did not persist", err)
	}
	d.Status = DeliveryPending
	d.AvailableAt = time.Now()
	if err = store.UpdateDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.Deliveries(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range deliveries {
		if item.Destination == DestinationYouTube && item.Attempts != 0 {
			t.Fatal("progress consumed failure budget")
		}
	}
	if err = store.SaveYouTubeUpload(ctx, d, u); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired lease modified upload", err)
	}
	saved, err := other.YouTubeConnection(ctx)
	if err != nil || !bytes.Equal(saved.RefreshCipher, cipher) {
		t.Fatal("connection did not persist", err)
	}
}
