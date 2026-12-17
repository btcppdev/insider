package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

type testAPIIdentity struct {
	mu     sync.Mutex
	tokens map[string]apiPrincipal
	status int
}

func newAPITestServer(t *testing.T, store Store) (*Server, *testAPIIdentity) {
	t.Helper()
	scopes := []string{apiRead, apiWrite, apiReview, apiSchedule, apiAnalytics}
	identity := &testAPIIdentity{tokens: map[string]apiPrincipal{
		"reporter":    {ID: "reporter", Name: "Reporter", Roles: []string{"insider-reporter"}, Scopes: scopes},
		"other":       {ID: "other", Name: "Other reporter", Roles: []string{"insider-reporter"}, Scopes: scopes},
		"editor":      {ID: "editor", Name: "Editor", Roles: []string{"insider-editor"}, Scopes: scopes},
		"contributor": {ID: "contributor", Name: "Contributor", Roles: []string{"insider-contributor"}, Scopes: scopes},
		"reader":      {ID: "reader", Name: "Reader", Scopes: scopes},
		"read-only":   {ID: "reporter", Name: "Reporter", Roles: []string{"insider-reporter"}, Scopes: []string{apiRead}},
	}}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity.mu.Lock()
		defer identity.mu.Unlock()
		if identity.status != 0 {
			w.WriteHeader(identity.status)
			return
		}
		if r.URL.Path != "/api/v1/me/insider" {
			t.Errorf("wrong identity endpoint: %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		principal, ok := identity.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(401)
			return
		}
		scope := r.URL.Query().Get("scope")
		allowed := false
		for _, s := range principal.Scopes {
			if scope == s {
				allowed = true
			}
		}
		if !allowed {
			w.WriteHeader(403)
			return
		}
		principal.Scope = scope
		_ = json.NewEncoder(w).Encode(map[string]any{"data": principal})
	}))
	t.Cleanup(upstream.Close)
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: upstream.URL}, store, log.New(io.Discard, "", 0))
	return server, identity
}

func apiTestRequest(t *testing.T, server *Server, token, method, path, body, version string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if version != "" {
		r.Header.Set("If-Match", version)
	}
	w := httptest.NewRecorder()
	server.Routes().ServeHTTP(w, r)
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("API response cacheable: %s", w.Header().Get("Cache-Control"))
	}
	return w
}

func apiTestData(t *testing.T, w *httptest.ResponseRecorder, status int) *apiPublicationView {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got %d want %d: %s", w.Code, status, w.Body.String())
	}
	var result struct{ Data apiPublicationView }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return &result.Data
}

func apiTestCreate(t *testing.T, server *Server, token, title string) (*apiPublicationView, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"title": title, "markdown": "Opening.\n\nClosing."})
	w := apiTestRequest(t, server, token, "POST", "/api/v1/publications", string(body), "")
	return apiTestData(t, w, 201), w.Header().Get("ETag")
}

func TestEditorialAPIAuthentication(t *testing.T) {
	store := NewMemoryStore()
	server, identity := newAPITestServer(t, store)
	for _, tc := range []struct {
		token  string
		status int
	}{{"", 401}, {"revoked", 401}, {"reader", 403}, {"contributor", 403}, {"reporter", 200}} {
		w := apiTestRequest(t, server, tc.token, "GET", "/api/v1/publications", "", "")
		if w.Code != tc.status {
			t.Fatalf("%q: %d %s", tc.token, w.Code, w.Body.String())
		}
	}
	w := apiTestRequest(t, server, "read-only", "POST", "/api/v1/publications", `{"title":"Denied"}`, "")
	if w.Code != 403 {
		t.Fatalf("scope escalation: %d", w.Code)
	}
	for _, operation := range []struct{ method, path string }{
		{"PATCH", "/api/v1/publications/post"}, {"POST", "/api/v1/publications/post/review"},
		{"POST", "/api/v1/publications/post/revision"}, {"POST", "/api/v1/publications/post/revision/approve"},
		{"POST", "/api/v1/publications/post/schedule"}, {"POST", "/api/v1/publications/post/unschedule"},
	} {
		if w := apiTestRequest(t, server, "read-only", operation.method, operation.path, `{}`, `"version"`); w.Code != 403 {
			t.Fatalf("scope escalation: %s %s = %d", operation.method, operation.path, w.Code)
		}
	}
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, editorialUser("editor", "insider-editor"))
	r := httptest.NewRequest("GET", "/api/v1/publications", nil)
	for _, c := range cookie.Result().Cookies() {
		r.AddCookie(c)
	}
	w = httptest.NewRecorder()
	server.Routes().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("browser cookie authenticated API")
	}
	identity.mu.Lock()
	principal := identity.tokens["reporter"]
	principal.Roles = nil
	identity.tokens["reporter"] = principal
	identity.mu.Unlock()
	if w := apiTestRequest(t, server, "reporter", "GET", "/api/v1/publications", "", ""); w.Code != 403 {
		t.Fatal("role revocation not respected")
	}
	identity.mu.Lock()
	delete(identity.tokens, "reporter")
	identity.mu.Unlock()
	if w := apiTestRequest(t, server, "reporter", "GET", "/api/v1/publications", "", ""); w.Code != 401 {
		t.Fatal("token revocation not respected")
	}
	identity.mu.Lock()
	identity.status = 500
	identity.mu.Unlock()
	if w := apiTestRequest(t, server, "editor", "GET", "/api/v1/publications", "", ""); w.Code != 503 {
		t.Fatal("identity failure did not fail closed")
	}
	identity.mu.Lock()
	identity.status = 429
	identity.mu.Unlock()
	if w := apiTestRequest(t, server, "editor", "GET", "/api/v1/publications", "", ""); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatal("identity rate limit was not surfaced")
	}
	identity.mu.Lock()
	identity.status = 0
	identity.mu.Unlock()
	if err := store.BeginAccountDeletion(context.Background(), "editor", "account-deleted:editor", time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := apiTestRequest(t, server, "editor", "GET", "/api/v1/publications", "", ""); w.Code != 401 {
		t.Fatalf("deleted account retained API access: %d", w.Code)
	}
}

func TestEditorialAPIWorkflow(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testEditorialAPIWorkflow(t, NewMemoryStore()) })
	t.Run("postgres", func(t *testing.T) { testEditorialAPIWorkflow(t, sessionTestStore(t)) })
}

func testEditorialAPIWorkflow(t *testing.T, store Store) {
	server, _ := newAPITestServer(t, store)
	p, version := apiTestCreate(t, server, "reporter", "A report")
	path := "/api/v1/publications/" + p.ID
	if p.Status != StatusDraft || len(p.Authors) != 1 || p.Authors[0].ID != "reporter" || len(p.Destinations) != 1 || p.Destinations[0] != DestinationWeb {
		t.Fatalf("unsafe creation defaults: %#v", p)
	}
	if duplicate := apiTestRequest(t, server, "reporter", "POST", "/api/v1/publications", `{"title":"A report"}`, ""); duplicate.Code != 409 {
		t.Fatalf("duplicate slug accepted: %d %s", duplicate.Code, duplicate.Body.String())
	}
	for _, tc := range []struct {
		body, version string
		status        int
	}{
		{`{"title":"No version"}`, "", 428}, {`{"title":"Stale"}`, `"old"`, 412},
		{`{"status":"published"}`, version, 400}, {`{"authors":[{"id":"editor"}]}`, version, 400},
		{`{"title":""}`, version, 422}, {`null`, version, 400}, {`{"title":"first"} {}`, version, 400},
		{`{"title":null}`, version, 400}, {`{"tags":null}`, version, 400},
		{`{"media":{"url":"https://example.com/video.mp4","unknown":true}}`, version, 422},
		{`{"publish_at":"tomorrow"}`, version, 422},
	} {
		w := apiTestRequest(t, server, "reporter", "PATCH", path, tc.body, tc.version)
		if w.Code != tc.status {
			t.Fatalf("bad mutation: %d want %d: %s", w.Code, tc.status, w.Body.String())
		}
	}
	permissions := apiTestData(t, apiTestRequest(t, server, "other", "GET", path, "", ""), 200).Permissions
	if permissions["edit_draft"] || permissions["approve_revision"] || permissions["review"] || !permissions["suggest"] {
		t.Fatal("API advertised direct editing for a reviewer", permissions)
	}
	w := apiTestRequest(t, server, "other", "PATCH", path, `{"subtitle":"Unapproved edit"}`, version)
	if w.Code != 403 {
		t.Fatal("reviewer directly edited another draft", w.Code)
	}
	w = apiTestRequest(t, server, "editor", "PATCH", path, `{"subtitle":"Edited by an editor"}`, version)
	p = apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if p.Subtitle != "Edited by an editor" {
		t.Fatal("editor could not edit draft")
	}
	w = apiTestRequest(t, server, "reporter", "POST", path+"/review", "", version)
	p = apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if p.Status != StatusReview {
		t.Fatal("review transition failed")
	}
	w = apiTestRequest(t, server, "other", "POST", path+"/revision", `{"note":"Please check this wording.","changes":{"markdown":"Proposed wording."}}`, version)
	p = apiTestData(t, w, 201)
	staleVersion := version
	version = w.Header().Get("ETag")
	if *p.Markdown == "Proposed wording." || p.PendingRevision == nil || *p.PendingRevision.Content.Markdown != "Proposed wording." || p.PendingRevision.Note != "Please check this wording." {
		t.Fatalf("proposal changed canonical content or lost note: %#v", p)
	}
	if w := apiTestRequest(t, server, "editor", "POST", path+"/revision/approve", "", staleVersion); w.Code != 412 {
		t.Fatal("stale approval allowed")
	}
	if w := apiTestRequest(t, server, "other", "POST", path+"/revision", `{"changes":{"title":"Overwrite proposal"}}`, version); w.Code != 409 {
		t.Fatal("pending revision overwritten")
	}
	current := apiTestRequest(t, server, "reporter", "GET", path+"/source.md", "", "")
	pending := apiTestRequest(t, server, "reporter", "GET", path+"/source.md?revision=pending", "", "")
	if current.Code != 200 || strings.Contains(current.Body.String(), "Proposed wording.") || !strings.Contains(pending.Body.String(), "Proposed wording.") || !strings.Contains(pending.Body.String(), "title:") {
		t.Fatal("source revision boundary failed")
	}
	w = apiTestRequest(t, server, "editor", "POST", path+"/revision/approve", "", version)
	p = apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if *p.Markdown != "Proposed wording." || p.HasPendingRevision {
		t.Fatal("approval did not apply revision")
	}
	future := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	scheduleBody, _ := json.Marshal(map[string]any{"publish_at": future})
	if w := apiTestRequest(t, server, "other", "POST", path+"/schedule", string(scheduleBody), version); w.Code != 403 {
		t.Fatal("reporter scheduled another person's post")
	}
	w = apiTestRequest(t, server, "reporter", "POST", path+"/schedule", string(scheduleBody), version)
	p = apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if p.Status != StatusScheduled || p.PublishAt == nil || !p.PublishAt.Equal(future) {
		t.Fatal("schedule not persisted")
	}
	if w := apiTestRequest(t, server, "reporter", "PATCH", path, `{"markdown":"Bypass review"}`, version); w.Code != 409 {
		t.Fatal("scheduled content changed directly")
	}
	w = apiTestRequest(t, server, "other", "POST", path+"/revision", `{"note":"Scheduled revision","changes":{"title":"New headline"}}`, version)
	apiTestData(t, w, 201)
	version = w.Header().Get("ETag")
	if w := apiTestRequest(t, server, "editor", "POST", path+"/schedule", string(scheduleBody), version); w.Code != 409 {
		t.Fatal("scheduled over pending revision")
	}
	w = apiTestRequest(t, server, "other", "POST", path+"/revision/approve", "", version)
	if w.Code != 403 {
		t.Fatal("reviewer approved revision", w.Code)
	}
	w = apiTestRequest(t, server, "reporter", "POST", path+"/revision/approve", "", version)
	p = apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if p.Status != StatusScheduled || p.Title != "New headline" || !p.PublishAt.Equal(future) {
		t.Fatal("approved scheduled revision lost its schedule")
	}
	w = apiTestRequest(t, server, "editor", "POST", path+"/schedule", `{}`, version)
	apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	w = apiTestRequest(t, server, "editor", "POST", path+"/unschedule", "", version)
	p = apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if p.Status != StatusDraft {
		t.Fatal("unschedule failed")
	}
	if _, err := store.PublishDue(context.Background(), future.Add(time.Minute), 10); err != nil {
		t.Fatal(err)
	}
	saved, err := store.GetByID(context.Background(), p.ID)
	if err != nil || saved.Status != StatusDraft {
		t.Fatal("unscheduled post published")
	}
	w = apiTestRequest(t, server, "editor", "POST", path+"/schedule", string(scheduleBody), version)
	apiTestData(t, w, 200)
	if _, err := store.PublishDue(context.Background(), future.Add(time.Minute), 10); err != nil {
		t.Fatal(err)
	}
	saved, err = store.GetByID(context.Background(), p.ID)
	if err != nil || saved.Status != StatusPublished || saved.Title != "New headline" {
		t.Fatal("scheduled post did not enter normal publishing pipeline")
	}
	w = apiTestRequest(t, server, "other", "GET", path, "", "")
	version = w.Header().Get("ETag")
	for _, body := range []string{`{}`, `{"changes":null}`} {
		if w := apiTestRequest(t, server, "other", "POST", path+"/revision", body, version); w.Code != 422 {
			t.Fatal("missing revision changes accepted")
		}
	}
	if w := apiTestRequest(t, server, "other", "POST", path+"/revision", `{"changes":{"email_subject":"Change published delivery"}}`, version); w.Code != 409 {
		t.Fatal("published distribution changed through a revision")
	}
	w = apiTestRequest(t, server, "other", "POST", path+"/revision", `{"note":"Correct the live story","changes":{"markdown":"Approved correction."}}`, version)
	p = apiTestData(t, w, 201)
	version = w.Header().Get("ETag")
	if *p.Markdown == "Approved correction." || p.Status != StatusPublished {
		t.Fatal("unapproved revision affected live content")
	}
	w = apiTestRequest(t, server, "other", "POST", path+"/revision/approve", "", version)
	if w.Code != 403 {
		t.Fatal("reviewer approved revision", w.Code)
	}
	w = apiTestRequest(t, server, "reporter", "POST", path+"/revision/approve", "", version)
	p = apiTestData(t, w, 200)
	if p.Status != StatusPublished || *p.Markdown != "Approved correction." || p.HasPendingRevision {
		t.Fatal("published correction was not applied")
	}
	saved, _ = store.GetByID(context.Background(), p.ID)
	if saved.ReviewNote != "" {
		t.Fatal("private revision note retained on published record")
	}
}

func TestEditorialAPIFiltersAndAnalytics(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	p, version := apiTestCreate(t, server, "reporter", "First analysis")
	other, _ := apiTestCreate(t, server, "other", "Second analysis")
	path := "/api/v1/publications/" + p.ID
	list := apiTestRequest(t, server, "reporter", "GET", "/api/v1/publications?limit=1", "", "")
	var result struct {
		Data struct {
			Items []apiPublicationView
			Next  string
		}
	}
	if err := json.Unmarshal(list.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data.Items) != 1 || result.Data.Next == "" || result.Data.Items[0].Markdown != nil {
		t.Fatal("pagination or summary failed")
	}
	first := result.Data.Items[0].ID
	next := apiTestRequest(t, server, "reporter", "GET", result.Data.Next, "", "")
	if err := json.Unmarshal(next.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data.Items) != 1 || result.Data.Items[0].ID == first || result.Data.Next != "" {
		t.Fatal("pagination repeated or dropped items")
	}
	filtered := apiTestRequest(t, server, "reporter", "GET", "/api/v1/publications?author_id=me&status=draft&kind=article&q=First", "", "")
	if strings.Contains(filtered.Body.String(), other.ID) || !strings.Contains(filtered.Body.String(), p.ID) {
		t.Fatal("filters failed")
	}
	for _, query := range []string{"limit=101", "limit=no", "status=banana", "series=no", "updated_since=today", "cursor=bad", "unknown=1"} {
		if w := apiTestRequest(t, server, "reporter", "GET", "/api/v1/publications?"+query, "", ""); w.Code != 400 {
			t.Fatalf("invalid filter accepted: %s", query)
		}
	}
	if err := store.UpdateCampaignStats(context.Background(), p.ID, PublicationStats{Recipients: 10, Sent: 8, Delivered: 7, Bounced: 1, UniqueOpens: 3, TotalOpens: 4, WebViews: 20}); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	stats := store.stats[p.ID]
	stats.WebViews, stats.UniqueOpens, stats.TotalOpens = 20, 3, 4
	store.stats[p.ID] = stats
	store.mu.Unlock()
	if err := store.ReplaceDeliveries(context.Background(), p.ID, []*Delivery{{PublicationID: p.ID, Destination: DestinationEmail, Status: DeliveryFailed, LastError: "private@example.com secret", Payload: json.RawMessage(`{"email":"private@example.com"}`)}}); err != nil {
		t.Fatal(err)
	}
	analytics := apiTestRequest(t, server, "reporter", "GET", path+"/analytics", "", "")
	deliveries := apiTestRequest(t, server, "reporter", "GET", path+"/deliveries", "", "")
	for _, w := range []*httptest.ResponseRecorder{analytics, deliveries} {
		if w.Code != 200 || strings.Contains(w.Body.String(), "private@example.com") || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("analytics privacy: %d %s", w.Code, w.Body.String())
		}
	}
	if !strings.Contains(analytics.Body.String(), `"estimated_unique_opens":3`) || !strings.Contains(analytics.Body.String(), `"provider_accepted":8`) {
		t.Fatal("analytics counters incorrect")
	}
	if !strings.Contains(analytics.Body.String(), `"paywall_previews":0`) || !strings.Contains(analytics.Body.String(), `"nostr_views":null`) || !strings.Contains(analytics.Body.String(), `"metrics":null`) {
		t.Fatal("reach counts or unavailable platform states missing")
	}
	if w := apiTestRequest(t, server, "reporter", "GET", "/api/v1/publications/"+other.ID+"/analytics", "", ""); w.Code != 403 {
		t.Fatal("reporter read another author's analytics")
	}
	if w := apiTestRequest(t, server, "read-only", "GET", path+"/analytics", "", ""); w.Code != 403 {
		t.Fatal("analytics scope bypass")
	}
	w := apiTestRequest(t, server, "reporter", "POST", path+"/revision", `{"changes":{"title":"Discard me"}}`, version)
	apiTestData(t, w, 201)
	w = apiTestRequest(t, server, "editor", "POST", path+"/revision/discard", "", w.Header().Get("ETag"))
	if got := apiTestData(t, w, 200); got.HasPendingRevision || got.Title != "First analysis" {
		t.Fatal("discard altered current title")
	}
}

func TestEditorialAPINostrApprovalBoundary(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	p, version := apiTestCreate(t, server, "reporter", "Nostr article")
	path := "/api/v1/publications/" + p.ID
	future := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	body, _ := json.Marshal(map[string]any{"destinations": []string{"web", "nostr"}, "publish_at": future})
	w := apiTestRequest(t, server, "reporter", "PATCH", path, string(body), version)
	apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if w := apiTestRequest(t, server, "reporter", "POST", path+"/schedule", `{}`, version); w.Code != 409 || !strings.Contains(w.Body.String(), "nostr_approval_required") {
		t.Fatal("Nostr approval bypass")
	}
	publication, _ := store.GetByID(context.Background(), p.ID)
	event := publicationNostrEvent(publication, server.config.BaseURL, time.Now())
	signed := toNostrEvent(event)
	if err := signed.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	signing := &NostrSigning{PublicationID: p.ID, RequestID: "approval", State: NostrSigningSigned, SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, SignedEvent: fromNostrEvent(signed), EventID: signed.ID.Hex(), SignerPubKey: signed.PubKey.Hex()}
	if err := store.BeginNostrSigning(context.Background(), signing); err != nil {
		t.Fatal(err)
	}
	w = apiTestRequest(t, server, "reporter", "POST", path+"/schedule", `{}`, version)
	apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	w = apiTestRequest(t, server, "reporter", "POST", path+"/unschedule", "", version)
	apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	w = apiTestRequest(t, server, "reporter", "PATCH", path, `{"title":"Changed after approval"}`, version)
	apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	if w := apiTestRequest(t, server, "reporter", "POST", path+"/schedule", `{}`, version); w.Code != 409 {
		t.Fatal("stale Nostr approval accepted")
	}
}

func TestEditorialAPIDiscoveryAndUnknownRoutes(t *testing.T) {
	server, _ := newAPITestServer(t, NewMemoryStore())
	for _, path := range []string{"/api/v1", "/api/v1/", "/api/v1/openapi.json"} {
		w := apiTestRequest(t, server, "", "GET", path, "", "")
		if w.Code != 200 || !json.Valid(w.Body.Bytes()) {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	for _, path := range []string{"/api/v1/missing", "/api/v1/publications/missing/delete"} {
		w := apiTestRequest(t, server, "reporter", "GET", path, "", "")
		if w.Code != 404 || !json.Valid(w.Body.Bytes()) {
			t.Fatal("unknown route escaped API")
		}
	}
	w := apiTestRequest(t, server, "editor", "DELETE", "/api/v1/publications/post", "", "")
	if w.Code != 405 || !strings.Contains(w.Header().Get("Allow"), "PATCH") || !json.Valid(w.Body.Bytes()) {
		t.Fatal("method error did not return JSON and Allow header")
	}
}

func TestEditorialAPIConcurrentEdits(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			server, _ := newAPITestServer(t, store)
			p, version := apiTestCreate(t, server, "reporter", "Concurrent article")
			start := make(chan struct{})
			results := make(chan int, 2)
			for _, body := range []string{`{"title":"First writer"}`, `{"title":"Second writer"}`} {
				go func(body string) {
					<-start
					w := apiTestRequest(t, server, "reporter", "PATCH", "/api/v1/publications/"+p.ID, body, version)
					results <- w.Code
				}(body)
			}
			close(start)
			first, second := <-results, <-results
			if !((first == 200 && second == 412) || (first == 412 && second == 200)) {
				t.Fatalf("concurrent edits: %d, %d; want one save and one conflict", first, second)
			}
		})
	}
}

func TestEditorialAPISchedulingPolicies(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	w := apiTestRequest(t, server, "reporter", "POST", "/api/v1/publications", `{"title":"Security report","access":"members","tags":["security"]}`, "")
	p := apiTestData(t, w, 201)
	version := w.Header().Get("ETag")
	path := "/api/v1/publications/" + p.ID
	future := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	body, _ := json.Marshal(map[string]any{"publish_at": future})
	if w := apiTestRequest(t, server, "reporter", "POST", path+"/schedule", string(body), version); w.Code != 409 || !strings.Contains(w.Body.String(), "publication_policy") {
		t.Fatal("publication policy bypass")
	}
	w = apiTestRequest(t, server, "reporter", "PATCH", path, `{"permanent_paywall_acknowledged":true,"destinations":["web","email"],"email_streams":["insider.deep-dives"]}`, version)
	apiTestData(t, w, 200)
	version = w.Header().Get("ETag")
	body, _ = json.Marshal(map[string]any{"publish_at": future, "email_send_at": future.Add(-time.Minute)})
	if w := apiTestRequest(t, server, "reporter", "POST", path+"/schedule", string(body), version); w.Code != 409 || !strings.Contains(w.Body.String(), "email_before_publication") {
		t.Fatal("email scheduled before publication")
	}
	body, _ = json.Marshal(map[string]any{"publish_at": time.Now().Add(-time.Minute)})
	if w := apiTestRequest(t, server, "reporter", "POST", path+"/schedule", string(body), version); w.Code != 409 {
		t.Fatal("API used to publish immediately")
	}
	readiness := apiTestRequest(t, server, "other", "GET", path+"/readiness", "", "")
	if readiness.Code != 200 || !strings.Contains(readiness.Body.String(), "ownership_required") || !strings.Contains(readiness.Body.String(), `"ready_to_schedule":false`) {
		t.Fatal("readiness omitted blockers")
	}
	campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
	if err := store.ConfigureOpenAccessCampaign(context.Background(), p.ID, campaign); err != nil {
		t.Fatal(err)
	}
	w = apiTestRequest(t, server, "reporter", "GET", path, "", "")
	version = w.Header().Get("ETag")
	if w := apiTestRequest(t, server, "reporter", "PATCH", path, `{"access":"public"}`, version); w.Code != 409 || !strings.Contains(w.Body.String(), "access_conflict") {
		t.Fatal("campaign access policy bypass")
	}
}

func TestEditorialAPIDoesNotFollowIdentityRedirects(t *testing.T) {
	var calls int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(500)
	}))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	server := NewServer(ServerConfig{BitcoinPlusPlus: redirect.URL}, NewMemoryStore(), log.New(io.Discard, "", 0))
	w := apiTestRequest(t, server, "secret", "GET", "/api/v1/me", "", "")
	if w.Code != 503 || calls != 0 {
		t.Fatal("identity credential followed a redirect")
	}
}
