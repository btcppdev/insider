package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestXCoverJPEG(t *testing.T) {
	data, err := xCoverJPEG(image.NewNRGBA(image.Rect(10, 20, 3010, 1520)))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || decoded.Bounds().Dx() != 2048 || decoded.Bounds().Dy() != 1024 || len(data) > 5_000_000 {
		t.Fatal("cover did not preserve aspect ratio and limits", err)
	}
	r, g, b, _ := decoded.At(0, 0).RGBA()
	if r < 65000 || g < 65000 || b < 65000 {
		t.Fatal("transparent pixels were not flattened to white")
	}
}

func TestXCoverChangeInvalidatesPreview(t *testing.T) {
	store := NewMemoryStore()
	server, p, _ := scheduledEditFixture(t, store)
	before, _ := xArticlePayload(p, server.publisher.canonicalURL(p))
	stage, _, _ := store.ReserveXArticleStage(context.Background(), p, xArticleDigest(before), time.Now())
	store.CompleteXArticleStage(context.Background(), stage, "123", "", time.Now())
	p.CoverURL = "/media/new-cover.png"
	after, err := xArticlePayload(p, server.publisher.canonicalURL(p))
	if err != nil || xArticleDigest(before) == xArticleDigest(after) {
		t.Fatal("cover-only edit did not change preview digest", err)
	}
	var source xArticleSource
	json.Unmarshal(after, &source)
	if source.CoverURL != "https://insider.example/media/new-cover.png" {
		t.Fatal("relative cover URL not resolved", source.CoverURL)
	}
	server.publisher.X = &XPublisher{Token: "test", Store: store}
	if server.xArticlePreview(context.Background(), p).Current {
		t.Fatal("coverless preview reported current after adding artwork")
	}
	// An existing covered draft must also be replaced when its watermark
	// treatment changes, even though the article and source URL are unchanged.
	if source.CoverDesign == "" {
		t.Fatal("cover design is missing from preview identity")
	}
	source.CoverDesign = ""
	legacy, _ := json.Marshal(source)
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	stage, _, err = store.ReserveXArticleStage(context.Background(), p, xArticleDigest(legacy), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteXArticleStage(context.Background(), stage, "124", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if server.xArticlePreview(context.Background(), p).Current {
		t.Fatal("unwatermarked draft reported current")
	}
}

func TestXCoverFailureRetriesFrozenSource(t *testing.T) {
	store := NewMemoryStore()
	p, delivery := xArticleDeliveryFixture(t, store)
	p.CoverURL = "https://art.example/original.png"
	uploads, drafts, publishes := 0, 0, 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing user token")
		}
		switch r.URL.Path {
		case "/media":
			uploads++
			var body struct {
				Media    []byte `json:"media"`
				Category string `json:"media_category"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Category != "tweet_image" {
				t.Error("invalid media request")
			}
			if _, err := jpeg.Decode(bytes.NewReader(body.Media)); err != nil {
				t.Error("upload is not base64 JPEG", err)
			}
			if uploads == 1 {
				w.WriteHeader(403)
				io.WriteString(w, `{"secret":"do-not-expose"}`)
				return
			}
			io.WriteString(w, `{"data":{"id":"555"}}`)
		case "/draft":
			drafts++
			var body xArticleSource
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.CoverURL != "" || body.CoverDesign != "" || body.Cover == nil || body.Cover.ID != "555" {
				t.Error("draft missing cover or leaked internal source URL")
			}
			w.WriteHeader(201)
			io.WriteString(w, `{"data":{"id":"12345"}}`)
		case "/12345/publish":
			publishes++
			if publishes == 1 {
				w.WriteHeader(429)
				return
			}
			io.WriteString(w, `{"data":{"post_id":"98765"}}`)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer provider.Close()
	x := &XPublisher{Token: "test-token", Store: store, articleEndpoint: provider.URL, mediaEndpoint: provider.URL + "/media", CoverImage: func(_ context.Context, raw string) (image.Image, error) {
		if raw != "https://art.example/original.png" {
			t.Error("retry did not retain frozen cover", raw)
		}
		return image.NewRGBA(image.Rect(0, 0, 20, 10)), nil
	}}
	ctx := context.Background()
	canonical := "https://insider.example/p/" + p.Slug
	if _, err := x.Deliver(ctx, p, delivery, canonical); err == nil || errors.Is(err, ErrDeliveryUncertain) || !strings.Contains(err.Error(), "reconnect") || strings.Contains(err.Error(), "do-not-expose") {
		t.Fatal("cover authorization failure not actionable/retryable", err)
	}
	if drafts != 0 || publishes != 0 {
		t.Fatal("created or published coverless draft after failed upload")
	}
	p.CoverURL = "https://art.example/later-edit.png"
	if _, err := x.Deliver(ctx, p, delivery, canonical); err == nil || errors.Is(err, ErrDeliveryUncertain) {
		t.Fatal("publish rate limit was not retryable", err)
	}
	if _, err := x.Deliver(ctx, p, delivery, canonical); err != nil {
		t.Fatal(err)
	}
	if uploads != 2 || drafts != 1 || publishes != 2 {
		t.Fatal("retry duplicated upload/draft", uploads, drafts, publishes)
	}
}

func TestXCoverLoadFailurePreventsReadyDraft(t *testing.T) {
	store := NewMemoryStore()
	server, p, _ := scheduledEditFixture(t, store)
	p.CoverURL = "https://art.example/broken.png"
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	x := &XPublisher{Token: "test", Store: store, CoverImage: func(context.Context, string) (image.Image, error) { return nil, errors.New("unavailable") }}
	if err := x.StageArticle(context.Background(), p, server.publisher.canonicalURL(p)); err == nil {
		t.Fatal("missing cover was silently omitted")
	}
	stage, _ := store.XArticleStage(context.Background(), p.ID)
	if stage.State != "failed" || stage.ArticleID != "" || stage.LastError == "" {
		t.Fatal("missing cover reported ready", stage)
	}
}

func TestXLegacyTokenCanStillRefresh(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(xOAuthToken{AccessToken: "new", RefreshToken: "refresh-new", TokenType: "bearer", ExpiresIn: 7200, Scope: xOAuthPublishingScopes})
	}))
	defer provider.Close()
	store := NewMemoryStore()
	x := &XAuthorization{Config: xTestConfig(), Store: store, tokenEndpoint: provider.URL}
	cipher, err := x.encryptToken("123", xOAuthToken{AccessToken: "old", RefreshToken: "refresh", Scope: xOAuthPublishingScopes})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveXConnection(context.Background(), &XConnection{UserID: "123", Username: x.Config.Username, PublishingEnabled: true, TokenCipher: cipher, ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if token, err := x.access(context.Background(), true); err != nil || token != "new" {
		t.Fatal("media permission rollout broke existing text authorization", err)
	}
	if xHasScopes(xOAuthPublishingScopes) {
		t.Fatal("new connections must grant media permission")
	}
}
