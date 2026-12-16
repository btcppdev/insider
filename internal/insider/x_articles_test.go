package insider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestXArticleContent(t *testing.T) {
	p := testPublication()
	p.Markdown = "# Heading\n\n😀 **bold** and [linked](https://example.com/source).\n\n- First\n- Second\n\n1. Ordered\n\n> Quoted\n\n```go\nprintln(1)\n```\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n\n![Image](https://example.com/image.png)\n\n[unsafe](javascript:alert(1))\n\n<script>hiddenScript()</script>"
	body, err := xArticlePayload(p, "https://insider.example/p/story")
	if err != nil {
		t.Fatal(err)
	}
	var draft xArticleDraft
	if err := json.Unmarshal(body, &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Title != p.Title || strings.Contains(string(body), "javascript:") || strings.Contains(string(body), `\u003cscript`) {
		t.Fatal("invalid draft", string(body))
	}
	kinds := map[string]bool{}
	for _, block := range draft.Content.Blocks {
		kinds[block.Type] = true
		if block.Text == "😀 bold and linked." {
			if len(block.Styles) != 1 || block.Styles[0].Offset != 3 || block.Styles[0].Length != 4 || block.Styles[0].Style != "bold" {
				t.Fatalf("incorrect UTF-16 style range: %#v", block)
			}
			if len(block.Ranges) != 1 || block.Ranges[0].Offset != 12 || block.Ranges[0].Length != 6 {
				t.Fatalf("incorrect link range: %#v", block)
			}
		}
	}
	for _, kind := range []string{"header-one", "unordered-list-item", "ordered-list-item", "blockquote", "atomic"} {
		if !kinds[kind] {
			t.Errorf("missing %s", kind)
		}
	}
	for _, expected := range []string{"println(1)", "| A | B |", "https://example.com/source", "https://insider.example/p/story"} {
		if !strings.Contains(string(body), expected) {
			t.Errorf("lost %s", expected)
		}
	}
}

func TestXArticlePaywallCutoff(t *testing.T) {
	for _, access := range []AccessLevel{AccessMembers, AccessSubscribers} {
		for _, manual := range []bool{true, false} {
			p := testPublication()
			p.Access = access
			p.Markdown = strings.Repeat("visible ", 20)
			if manual {
				p.Markdown += "\n\n" + EditorPreviewBreak + "\n\n"
			}
			p.Markdown += "private-tail [secret](https://private.example) ![media](https://private.example/media)"
			body, err := xArticlePayload(p, "https://insider.example/p/story")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), "private") || strings.Contains(string(body), EditorPreviewBreak) {
				t.Fatalf("protected content leaked: %s", body)
			}
			var draft xArticleDraft
			_ = json.Unmarshal(body, &draft)
			blocks := draft.Content.Blocks
			if blocks[len(blocks)-2].Text != MemberPreviewText(p.Markdown, MemberPreviewPercent) || blocks[len(blocks)-1].Text != "Read the full article on bitcoin++ Insider Edition" {
				t.Fatalf("incorrect cutoff: %#v", blocks)
			}
			if len(draft.Content.Entities) != 1 || draft.Content.Entities[0].Value.Data["url"] != "https://insider.example/p/story" {
				t.Fatal("missing canonical link")
			}
		}
	}
}

func xArticleDeliveryFixture(t *testing.T, store Store) (*Publication, *Delivery) {
	t.Helper()
	p := testPublication()
	p.ID, p.Slug, p.XFormat = "", "x-article-"+randomID(), "article"
	p.CoverURL = "" // Covers have their own upload/retry integration tests.
	p.Status, p.Kind, p.Access, p.Media = StatusDraft, KindArticle, AccessMembers, nil
	p.PermanentPaywallAcknowledged = true
	p.Markdown = "Public opening.\n\n" + EditorPreviewBreak + "\n\nprivate-tail"
	p.Destinations = []Destination{DestinationWeb, DestinationX}
	ctx := context.Background()
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.GetByID(ctx, p.ID)
	if err != nil || loaded.XFormat != "article" {
		t.Fatal("format did not persist", err)
	}
	if err := store.PublishNow(ctx, p); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.ClaimDeliveries(ctx, "x-article-worker", time.Now(), time.Minute, 10)
	if err != nil || len(deliveries) != 1 {
		t.Fatal(deliveries, err)
	}
	return p, deliveries[0]
}

func testXArticlePublishing(t *testing.T, store Store) {
	p, d := xArticleDeliveryFixture(t, store)
	ctx := context.Background()
	drafts, publishes := 0, 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" || r.Method != "POST" {
			t.Error("missing user authorization")
		}
		switch r.URL.Path {
		case "/draft":
			drafts++
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), "Public opening.") || strings.Contains(string(body), "private-tail") || !strings.Contains(string(body), "/p/"+p.Slug) {
				t.Error("unsafe draft", string(body))
			}
			w.WriteHeader(201)
			io.WriteString(w, `{"data":{"id":"12345","title":"Story"}}`)
		case "/12345/publish":
			publishes++
			if publishes == 1 {
				w.WriteHeader(429)
				return
			}
			io.WriteString(w, `{"data":{"post_id":"98765"}}`)
		default:
			t.Error("unexpected endpoint", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer provider.Close()
	newPublisher := func() *XPublisher {
		return &XPublisher{Token: "test-token", Store: store.(XPostStore), HTTP: provider.Client(), articleEndpoint: provider.URL}
	}
	if _, err := newPublisher().Deliver(ctx, p, d, "https://insider.example/p/"+p.Slug); err == nil || errors.Is(err, ErrDeliveryUncertain) {
		t.Fatal("explicit rejection should be retryable", err)
	}
	// A fresh worker resumes the saved draft even if the in-memory source changes.
	p.Markdown, p.XFormat = "Changed since attempt", "post"
	for i := 0; i < 2; i++ {
		result, err := newPublisher().Deliver(ctx, p, d, "https://insider.example/p/"+p.Slug)
		if err != nil || result.ExternalID != "98765" {
			t.Fatal(result, err)
		}
	}
	if drafts != 1 || publishes != 2 {
		t.Fatalf("duplicate Article: %d drafts, %d publishes", drafts, publishes)
	}
}

func TestXArticlePublishingMemory(t *testing.T)   { testXArticlePublishing(t, NewMemoryStore()) }
func TestXArticlePublishingPostgres(t *testing.T) { testXArticlePublishing(t, sessionTestStore(t)) }

func testXArticleUncertain(t *testing.T, store Store, phase string) {
	p, d := xArticleDeliveryFixture(t, store)
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/draft" && phase == "publish" {
			w.WriteHeader(201)
			io.WriteString(w, `{"data":{"id":"12345"}}`)
			return
		}
		w.WriteHeader(503)
	}))
	defer provider.Close()
	x := &XPublisher{Token: "test-token", Store: store.(XPostStore), HTTP: provider.Client(), articleEndpoint: provider.URL}
	for i := 0; i < 2; i++ {
		if _, err := x.Deliver(context.Background(), p, d, "https://insider.example/p/"+p.Slug); !errors.Is(err, ErrDeliveryUncertain) {
			t.Fatal("ambiguous Article send retried", err)
		}
	}
	want := 1
	if phase == "publish" {
		want = 2
	}
	if calls != want {
		t.Fatal("uncertain request was repeated", calls)
	}
}
func TestXArticleUncertainMemory(t *testing.T) {
	for _, phase := range []string{"draft", "publish"} {
		t.Run(phase, func(t *testing.T) { testXArticleUncertain(t, NewMemoryStore(), phase) })
	}
}
func TestXArticleUncertainPostgres(t *testing.T) {
	for _, phase := range []string{"draft", "publish"} {
		t.Run(phase, func(t *testing.T) { testXArticleUncertain(t, sessionTestStore(t), phase) })
	}
}

func testXArticleDraftRecovery(t *testing.T, store Store) {
	p, d := xArticleDeliveryFixture(t, store)
	ctx := context.Background()
	xstore := store.(XPostStore)
	body, _ := xArticlePayload(p, "https://insider.example/p/"+p.Slug)
	attempt, err := xstore.ReserveXArticle(ctx, d, body)
	if err != nil {
		t.Fatal(err)
	}
	if err = xstore.SaveXArticleDraft(ctx, attempt, "12345"); err != nil {
		t.Fatal(err)
	}
	resumed, err := xstore.ReserveXArticle(ctx, d, body)
	if err != nil || resumed.ArticleID != "12345" || resumed.State != "drafted" {
		t.Fatal("lost persisted draft", resumed, err)
	}
	attempt.ArticleID = "12345"
	if err := xstore.BeginXArticlePublish(ctx, d, attempt); err == nil {
		t.Fatal("stale attempt published")
	}
	if err := store.CancelDelivery(ctx, p.ID, DestinationX); err != nil {
		t.Fatal(err)
	}
	if err := xstore.BeginXArticlePublish(ctx, d, resumed); err == nil {
		t.Fatal("canceled draft published")
	}
}
func TestXArticleDraftRecoveryMemory(t *testing.T) { testXArticleDraftRecovery(t, NewMemoryStore()) }
func TestXArticleDraftRecoveryPostgres(t *testing.T) {
	testXArticleDraftRecovery(t, sessionTestStore(t))
}

func TestXArticleAPI(t *testing.T) {
	server, _ := newAPITestServer(t, NewMemoryStore())
	p, version := apiTestCreate(t, server, "reporter", "X Article")
	path := "/api/v1/publications/" + p.ID
	w := apiTestRequest(t, server, "reporter", "PATCH", path, `{"x_format":"article","x_cover_position":"bottom","destinations":["web","x"]}`, version)
	updated := apiTestData(t, w, 200)
	if updated.XFormat != "article" || updated.XCoverPosition != "bottom" {
		t.Fatal("lost Article format or crop position")
	}
	version = w.Header().Get("ETag")
	w = apiTestRequest(t, server, "reporter", "PATCH", path, `{"x_cover_position":"unknown"}`, version)
	if w.Code != 422 {
		t.Fatal("accepted invalid crop position", w.Code, w.Body.String())
	}
	w = apiTestRequest(t, server, "reporter", "PATCH", path, `{"x_format":"unknown"}`, version)
	if w.Code != 422 {
		t.Fatal("accepted invalid X format", w.Code, w.Body.String())
	}
	loaded, _ := server.store.GetByID(context.Background(), p.ID)
	if err := server.store.PublishNow(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	w = apiTestRequest(t, server, "reporter", "GET", path, "", "")
	version = w.Header().Get("ETag")
	w = apiTestRequest(t, server, "reporter", "PATCH", path, `{"x_format":"post"}`, version)
	if w.Code != 409 {
		t.Fatal("published distribution changed", w.Code, w.Body.String())
	}
}

func TestXArticleEditorAndExport(t *testing.T) {
	server, store, p, _ := editorialFixture(t)
	user := editorialUser("reporter", "insider-reporter")
	form := editorialForm(p, "draft")
	form.Set("x_format", "article")
	form.Set("x_cover_position", "bottom")
	form.Add("destinations", "x")
	response := editorialRequest(t, server, user, "POST", "/studio/articles/"+p.ID, form)
	if response.Code != http.StatusSeeOther {
		t.Fatal(response.Code, response.Body.String())
	}
	saved, err := store.GetByID(context.Background(), p.ID)
	if err != nil || saved.XFormat != "article" || !saved.DeliversTo(DestinationX) {
		t.Fatal("editor lost X settings", saved, err)
	}
	response = editorialRequest(t, server, user, "GET", "/studio/articles/"+p.ID+"/edit", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `<option value="article" selected>Native Article</option>`) {
		t.Fatal("editor lost the selected X format")
	}
	if !strings.Contains(publicationDocument(saved, "", true, false), `x_format: "article"`) {
		t.Fatal("export lost X format")
	}
	if !strings.Contains(publicationDocument(saved, "", true, false), `x_cover_position: "bottom"`) || templateContent(saved).Draft(user).XCoverPosition != "bottom" {
		t.Fatal("export or template lost crop position")
	}
}

func TestXArticleRequiresNativeConfiguration(t *testing.T) {
	p := testPublication()
	p.XFormat = "article"
	publisher := Publisher{BaseURL: "https://insider.example", WebhookURL: "https://adapter.example"}
	_, err := publisher.Deliver(context.Background(), p, &Delivery{PublicationID: p.ID, Destination: DestinationX})
	if !errors.Is(err, ErrDestinationNotConfigured) {
		t.Fatal("native Article fell back to a webhook", err)
	}
}
