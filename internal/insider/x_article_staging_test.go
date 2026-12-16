package insider

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testStagedXArticle(t *testing.T, store Store) {
	ctx := context.Background()
	server, p, _ := scheduledEditFixture(t, store)
	p.Destinations = []Destination{DestinationWeb, DestinationX}
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	var drafts int
	var uploads int
	var published []string
	xServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("unexpected method", r.Method)
		}
		if r.URL.Path == "/media" {
			uploads++
			io.WriteString(w, `{"data":{"id":"555"}}`)
		} else if r.URL.Path == "/draft" {
			drafts++
			body, _ := io.ReadAll(r.Body)
			if drafts == 2 && !strings.Contains(string(body), "Updated title") {
				t.Error("replacement did not use saved edits")
			}
			if drafts == 2 {
				var draft xArticleDraft
				if json.Unmarshal(body, &draft) != nil || draft.Cover == nil || draft.Cover.ID != "555" || draft.Cover.Category != "tweet_image" || strings.Contains(string(body), "insider_cover_url") {
					t.Error("replacement did not attach uploaded cover", string(body))
				}
			}
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"data":{"id":"%d"}}`, 100+drafts)
		} else {
			published = append(published, r.URL.Path)
			io.WriteString(w, `{"data":{"post_id":"9001"}}`)
		}
	}))
	defer xServer.Close()
	server.publisher.X = &XPublisher{Token: "test", Store: store.(XPostStore), articleEndpoint: xServer.URL, mediaEndpoint: xServer.URL + "/media", CoverImage: func(_ context.Context, raw string) (image.Image, error) {
		if raw != "https://art.example/new-cover.png" {
			t.Error("wrong cover source", raw)
		}
		return image.NewRGBA(image.Rect(0, 0, 10, 5)), nil
	}}
	server.stageScheduledXArticles(ctx)
	stages := store.(XArticleStageStore)
	stage, err := stages.XArticleStage(ctx, p.ID)
	if err != nil || stage.ArticleID != "101" || stage.State != "ready" || len(published) != 0 {
		t.Fatal("did not stage private draft", stage, err)
	}
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	server.stageScheduledXArticles(ctx)
	if drafts != 1 {
		t.Fatal("no-op save created another draft")
	}
	p.Title = "Updated title"
	p.CoverURL = "https://art.example/new-cover.png"
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if server.xArticlePreview(ctx, p).Current {
		t.Fatal("stale preview reported current")
	}
	server.stageScheduledXArticles(ctx)
	stage, _ = stages.XArticleStage(ctx, p.ID)
	if stage.ArticleID != "102" || len(stage.ObsoleteIDs) != 1 || stage.ObsoleteIDs[0] != "101" {
		t.Fatal("replacement lost draft history", stage)
	}
	if !server.xArticlePreview(ctx, p).Current {
		t.Fatal("latest draft not available to inspect")
	}
	if _, err := store.PublishDue(ctx, p.PublishAt.Add(time.Minute), 20); err != nil {
		t.Fatal(err)
	}
	p, _ = store.GetByID(ctx, p.ID)
	claimed, err := store.ClaimDeliveries(ctx, "test", time.Now().UTC().Add(2*time.Hour), 3*time.Hour, 20)
	if err != nil {
		t.Fatal(err)
	}
	var delivery *Delivery
	for _, d := range claimed {
		if d.Destination == DestinationX {
			delivery = d
		}
	}
	if delivery == nil {
		t.Fatal("missing X delivery")
	}
	if _, err := server.publisher.X.Deliver(ctx, p, delivery, server.publisher.canonicalURL(p)); err != nil {
		t.Fatal(err)
	}
	if drafts != 2 || uploads != 1 || len(published) != 1 || published[0] != "/102/publish" {
		t.Fatal("published wrong draft or created duplicate", drafts, published)
	}
	if _, err := server.publisher.X.Deliver(ctx, p, delivery, server.publisher.canonicalURL(p)); err != nil {
		t.Fatal(err)
	}
	if len(published) != 1 {
		t.Fatal("retry duplicated the public article")
	}
}

func TestStagedXArticleMemory(t *testing.T)   { testStagedXArticle(t, NewMemoryStore()) }
func TestStagedXArticlePostgres(t *testing.T) { testStagedXArticle(t, sessionTestStore(t)) }

func TestStagedXArticleConcurrentSave(t *testing.T) {
	store := NewMemoryStore()
	server, p, _ := scheduledEditFixture(t, store)
	var requests atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	xServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		if n == 1 {
			close(started)
			<-release
		}
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"data":{"id":"%d"}}`, n)
	}))
	defer xServer.Close()
	x := &XPublisher{Token: "test", Store: store, articleEndpoint: xServer.URL}
	ctx := context.Background()
	var wg sync.WaitGroup
	wg.Add(1)
	first := clonePublication(p)
	go func() {
		defer wg.Done()
		if err := x.StageArticle(ctx, first, server.publisher.canonicalURL(first)); err != nil {
			t.Error(err)
		}
	}()
	<-started
	p.Markdown = "Saved while the old draft was being created."
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := x.StageArticle(ctx, p, server.publisher.canonicalURL(p)); err != nil {
		t.Fatal(err)
	}
	close(release)
	wg.Wait()
	stage, _ := store.XArticleStage(ctx, p.ID)
	payload, _ := xArticlePayload(p, server.publisher.canonicalURL(p))
	if requests.Load() != 1 || stage.SourceDigest == xArticleDigest(payload) {
		t.Fatal("concurrent stage request or stale draft passed as current")
	}
	if err := x.StageArticle(ctx, p, server.publisher.canonicalURL(p)); err != nil {
		t.Fatal(err)
	}
	stage, _ = store.XArticleStage(ctx, p.ID)
	if requests.Load() != 2 || stage.SourceDigest != xArticleDigest(payload) || stage.ArticleID != "2" {
		t.Fatal("latest edits were not staged")
	}
}

func TestStagedXArticleFailureDoesNotPublishOldDraft(t *testing.T) {
	store := NewMemoryStore()
	server, p, _ := scheduledEditFixture(t, store)
	p.Destinations = []Destination{DestinationWeb, DestinationX}
	ctx := context.Background()
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	var drafts int
	var published string
	var reject bool
	xServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/draft" {
			drafts++
			if reject {
				w.WriteHeader(503)
				return
			}
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"data":{"id":"%d"}}`, drafts)
			return
		}
		published = r.URL.Path
		io.WriteString(w, `{"data":{"post_id":"999"}}`)
	}))
	defer xServer.Close()
	x := &XPublisher{Token: "test", Store: store, articleEndpoint: xServer.URL}
	canonical := server.publisher.canonicalURL(p)
	if err := x.StageArticle(ctx, p, canonical); err != nil {
		t.Fatal(err)
	}
	p.Markdown = "The saved replacement."
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	reject = true
	if err := x.StageArticle(ctx, p, canonical); err == nil {
		t.Fatal("failed replacement was reported ready")
	}
	stage, _ := store.XArticleStage(ctx, p.ID)
	if stage.State != "failed" || stage.ArticleID != "" {
		t.Fatal("old draft remained active", stage)
	}
	// Retrying status polls must not flood X while a failure is backed off.
	if err := x.StageArticle(ctx, p, canonical); err != nil {
		t.Fatal(err)
	}
	if drafts != 2 {
		t.Fatal("failed draft ignored backoff")
	}
	reject = false
	if _, err := store.PublishDue(ctx, p.PublishAt.Add(time.Minute), 20); err != nil {
		t.Fatal(err)
	}
	p, _ = store.GetByID(ctx, p.ID)
	deliveries, err := store.ClaimDeliveries(ctx, "test", time.Now().Add(2*time.Hour), 3*time.Hour, 20)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deliveries {
		if d.Destination == DestinationX {
			if _, err := x.Deliver(ctx, p, d, canonical); err != nil {
				t.Fatal(err)
			}
		}
	}
	if published != "/3/publish" {
		t.Fatal("published the obsolete preview", published)
	}
}
