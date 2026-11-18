package insider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func storyTestCard(t *testing.T, store Store, user *User, title string) *StoryCard {
	t.Helper()
	c := &StoryCard{Title: title, Brief: "A private pitch", Notes: "Confidential reporting plan", Stage: "idea"}
	if err := store.SaveStory(context.Background(), c, user, ""); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStoryBoardLifecycle(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			ctx := context.Background()
			reporter := editorialUser("reporter", "insider-reporter")
			other := editorialUser("other", "insider-reporter")
			c := storyTestCard(t, store, reporter, "A liquidity investigation")
			version := c.ETag()
			c.Assignee, c.AssigneeID, c.Stage, c.DueDate = "Another reporter", "other", "assigned", "2026-12-01"
			if err := store.SaveStory(ctx, c, other, version); err != nil {
				t.Fatal(err)
			}
			stale := cloneStory(c)
			stale.Notes = "overwrite"
			if err := store.SaveStory(ctx, stale, reporter, version); !errors.Is(err, ErrStoryConflict) {
				t.Fatal("stale overwrite accepted", err)
			}
			version = c.ETag()
			var wg sync.WaitGroup
			var mu sync.Mutex
			success := 0
			for i := 0; i < 6; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := store.CreateStoryDraft(ctx, c.ID, reporter, version)
					mu.Lock()
					defer mu.Unlock()
					if err == nil {
						success++
					} else if !errors.Is(err, ErrStoryConflict) {
						t.Errorf("conversion: %v", err)
					}
				}()
			}
			wg.Wait()
			if success != 1 {
				t.Fatalf("created %d drafts", success)
			}
			cards, err := store.Stories(ctx)
			if err != nil || len(cards) != 1 {
				t.Fatalf("cards: %v %v", cards, err)
			}
			c = cards[0]
			if c.Stage != "draft" || c.AssigneeID != "other" || c.DueDate != "2026-12-01" || c.Notes != "Confidential reporting plan" {
				t.Fatalf("lost pitch: %+v", c)
			}
			p, err := store.GetByID(ctx, c.Publication.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reporter.OwnsPublication(p) || other.OwnsPublication(p) || p.Dek != "" || p.Markdown != "" {
				t.Fatal("assignment changed ownership or leaked private planning into draft", p)
			}
			if deliveries, _ := store.Deliveries(ctx, p.ID); len(deliveries) != 0 {
				t.Fatal("creating a draft queued delivery")
			}
			for _, status := range []PublicationStatus{StatusReview, StatusScheduled, StatusPublished} {
				before := c.ETag()
				p.Status = status
				p.Markdown = "The story."
				at := time.Now().UTC().Add(time.Hour)
				p.PublishAt = &at
				if err := store.Save(ctx, p); err != nil {
					t.Fatal(err)
				}
				c, err = store.Story(ctx, c.ID)
				if err != nil {
					t.Fatal(err)
				}
				if c.Stage != string(status) || c.ETag() == before {
					t.Fatalf("stage/version did not follow post: %+v", c)
				}
				if err := store.SaveStory(ctx, cloneStory(c), reporter, before); !errors.Is(err, ErrStoryConflict) {
					t.Fatal("stale linked snapshot accepted", err)
				}
			}
			version = c.ETag()
			copy := cloneStory(c)
			copy.Stage = "idea"
			if err := store.SaveStory(ctx, copy, reporter, version); !errors.Is(err, ErrStoryTransition) {
				t.Fatal("board changed publication state", err)
			}
			c.Archived = true
			if err := store.SaveStory(ctx, c, other, version); err != nil {
				t.Fatal(err)
			}
			p, _ = store.GetByID(ctx, p.ID)
			if p.Status != StatusPublished {
				t.Fatal("archiving unpublished post")
			}
			if _, err := store.CreateStoryDraft(ctx, c.ID, other, c.ETag()); !errors.Is(err, ErrStoryArchived) {
				t.Fatal("archived card converted", err)
			}
			// Returned scheduling data must not alias the in-memory publication.
			*c.Publication.PublishAt = time.Time{}
			p, _ = store.GetByID(ctx, p.ID)
			if p.PublishAt.IsZero() {
				t.Fatal("board snapshot mutated publication")
			}
			items, _ := store.List(ctx, false)
			if len(items) != 1 || strings.Contains(items[0].Markdown, "Confidential") {
				t.Fatal("planning leaked to public article")
			}
		})
	}
}

func TestStoryBoardAutomaticCardsAndValidation(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			ctx := context.Background()
			user := editorialUser("reporter", "insider-reporter")
			p := storyDraft(&StoryCard{Title: "Directly created post"}, user)
			if err := store.SaveEditorial(ctx, p, user, time.Time{}); err != nil {
				t.Fatal(err)
			}
			cards, err := store.Stories(ctx)
			if err != nil || len(cards) != 1 || cards[0].AssigneeID != user.PersonID {
				t.Fatal("post not on board", cards, err)
			}
			p.Title = "Renamed article"
			if err := store.Save(ctx, p); err != nil {
				t.Fatal(err)
			}
			cards, _ = store.Stories(ctx)
			if len(cards) != 1 || cards[0].Publication.Title != p.Title {
				t.Fatal("post edit duplicated card or left stale title")
			}
			digest := &Publication{Title: "Weekly roundup", Slug: "digest-" + randomID(), Kind: KindDigest, Series: SeriesDeepDives, Authors: []Author{user.Author}, Status: StatusPublished, Access: AccessPublic, Destinations: []Destination{DestinationEmail}, EmailStreams: []string{SeriesDeepDives.NewsletterStream()}}
			if err := store.Save(ctx, digest); err != nil {
				t.Fatal(err)
			}
			cards, _ = store.Stories(ctx)
			if len(cards) != 1 {
				t.Fatal("digest on story board")
			}
			c := &StoryCard{Title: "Idea", Stage: "assigned"}
			if err := store.SaveStory(ctx, c, user, ""); err == nil {
				t.Fatal("assignment without person accepted")
			}
			c.Stage = "published"
			if err := store.SaveStory(ctx, c, user, ""); err == nil {
				t.Fatal("published pitch accepted")
			}
			c.Stage = "idea"
			c.DueDate = "2026-02-30"
			if err := store.SaveStory(ctx, c, user, ""); err == nil {
				t.Fatal("invalid date accepted")
			}
			c.DueDate = ""
			if err := store.SaveStory(ctx, c, editorialUser("contributor", "insider-contributor"), ""); !errors.Is(err, ErrEditorialForbidden) {
				t.Fatal("contributor wrote card", err)
			}
		})
	}
}

func storyResponse(t *testing.T, w *httptest.ResponseRecorder, status int) *StoryCard {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got %d want %d: %s", w.Code, status, w.Body.String())
	}
	var body struct{ Data StoryCard }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return &body.Data
}

func TestStoryBoardAPI(t *testing.T) {
	store := NewMemoryStore()
	server, identity := newAPITestServer(t, store)
	for _, tc := range []struct {
		token  string
		status int
	}{{"", 401}, {"reader", 403}, {"contributor", 403}, {"reporter", 200}, {"editor", 200}, {"read-only", 200}} {
		w := apiTestRequest(t, server, tc.token, "GET", "/api/v1/stories", "", "")
		if w.Code != tc.status {
			t.Fatalf("%s: %d", tc.token, w.Code)
		}
	}
	w := apiTestRequest(t, server, "read-only", "POST", "/api/v1/stories", `{"title":"Denied"}`, "")
	if w.Code != 403 {
		t.Fatal("read-only wrote card")
	}
	w = apiTestRequest(t, server, "reporter", "POST", "/api/v1/stories", `{"title":"Pitch","brief":"Private angle","notes":"Private source","assignee":"Other reporter","assignee_id":"other","due_date":"2026-12-01"}`, "")
	c := storyResponse(t, w, 201)
	etag := w.Header().Get("ETag")
	path := "/api/v1/stories/" + c.ID
	if c.Stage != "assigned" || w.Header().Get("Location") != path {
		t.Fatal("creation metadata wrong")
	}
	for _, tc := range []struct {
		body, version string
		code          int
	}{{`{"title":"Change"}`, "", 428}, {`{"title":"Change"}`, `"old"`, 412}, {`{"title":null}`, etag, 400}, {`{"notes":"Change","unknown":true}`, etag, 400}, {`{"stage":"published"}`, etag, 422}, {`{"due_date":"2026-11-31"}`, etag, 422}} {
		w = apiTestRequest(t, server, "other", "PATCH", path, tc.body, tc.version)
		if w.Code != tc.code {
			t.Fatalf("patch %s: %d %s", tc.body, w.Code, w.Body.String())
		}
	}
	w = apiTestRequest(t, server, "other", "PATCH", path, `{"notes":"Updated plan"}`, etag)
	c = storyResponse(t, w, 200)
	etag = w.Header().Get("ETag")
	if c.UpdatedBy != "other" {
		t.Fatal("reporter could not edit team card")
	}
	for _, suffix := range []string{"?assignee=me", "?stage=assigned&q=pitch", "?archived=all&limit=1"} {
		w = apiTestRequest(t, server, "other", "GET", "/api/v1/stories"+suffix, "", "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), c.ID) {
			t.Fatal("filter lost card", w.Body.String())
		}
	}
	w = apiTestRequest(t, server, "reporter", "POST", path+"/draft", `{}`, etag)
	c = storyResponse(t, w, 201)
	etag = w.Header().Get("ETag")
	if c.Stage != "draft" {
		t.Fatal("draft conversion not reflected")
	}
	w = apiTestRequest(t, server, "other", "PATCH", path, `{"stage":"published"}`, etag)
	if w.Code != 409 {
		t.Fatal("board API bypassed publishing")
	}
	w = apiTestRequest(t, server, "other", "POST", "/api/v1/publications/"+c.Publication.ID+"/schedule", `{"publish_at":"2035-01-01T12:00:00Z"}`, `"`+c.Publication.UpdatedAt.UTC().Format(time.RFC3339Nano)+`"`)
	if w.Code != 403 {
		t.Fatalf("assignment granted schedule rights: %d %s", w.Code, w.Body.String())
	}
	w = apiTestRequest(t, server, "editor", "PATCH", path, `{"archived":true}`, etag)
	c = storyResponse(t, w, 200)
	w = apiTestRequest(t, server, "reporter", "GET", "/api/v1/stories", "", "")
	if strings.Contains(w.Body.String(), c.ID) {
		t.Fatal("archive not hidden")
	}
	w = apiTestRequest(t, server, "reporter", "GET", "/api/v1/stories?archived=true", "", "")
	if !strings.Contains(w.Body.String(), c.ID) {
		t.Fatal("archive not accessible")
	}
	identity.mu.Lock()
	identity.tokens["reporter"] = apiPrincipal{ID: "reporter", Name: "Reporter", Scopes: []string{apiRead}}
	identity.mu.Unlock()
	if w := apiTestRequest(t, server, "reporter", "GET", path, "", ""); w.Code != 403 {
		t.Fatal("role revocation ignored")
	}
}

func TestStoryBoardAPIPagination(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	for i := 0; i < 5; i++ {
		storyTestCard(t, store, editorialUser("reporter", "insider-reporter"), "Idea")
	}
	next := "/api/v1/stories?limit=2"
	seen := map[string]bool{}
	for next != "" {
		w := apiTestRequest(t, server, "reporter", "GET", next, "", "")
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		var body struct {
			Data struct {
				Items []StoryCard
				Next  string
			}
		}
		json.Unmarshal(w.Body.Bytes(), &body)
		for _, c := range body.Data.Items {
			if seen[c.ID] {
				t.Fatal("duplicate pagination")
			}
			seen[c.ID] = true
		}
		next = body.Data.Next
	}
	if len(seen) != 5 {
		t.Fatal("missing cards")
	}
	for _, query := range []string{"limit=0", "limit=101", "cursor=bad!", "stage=nope", "archived=nope", "unexpected=1"} {
		w := apiTestRequest(t, server, "reporter", "GET", "/api/v1/stories?"+query, "", "")
		if w.Code != 400 {
			t.Fatal("invalid filter accepted", query)
		}
	}
}

func TestStoryBoardWebAccessAndForms(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	reporter := editorialUser("reporter", "insider-reporter")
	c := storyTestCard(t, store, reporter, "Private pitch <script>alert(1)</script>")
	for _, role := range []string{"insider-reporter", "insider-editor"} {
		for _, path := range []string{"/studio/board", "/studio/board/new", "/studio/board/" + c.ID} {
			w := editorialRequest(t, server, editorialUser(role, role), "GET", path, nil)
			if w.Code != 200 {
				t.Fatal("board rendering", path, w.Code, w.Body.String())
			}
			if strings.Contains(w.Body.String(), "<script>alert(1)</script>") {
				t.Fatal("pitch was not escaped")
			}
		}
	}
	for _, role := range []string{"insider-contributor", "reader"} {
		for _, path := range []string{"/studio/board", "/studio/board/" + c.ID} {
			w := editorialRequest(t, server, editorialUser(role, role), "GET", path, nil)
			if w.Code != 403 {
				t.Fatal("private board exposed", role, w.Code)
			}
		}
	}
	// Cookie authentication is insufficient for the bearer API.
	w := editorialRequest(t, server, reporter, "GET", "/api/v1/stories", nil)
	if w.Code != 401 {
		t.Fatal("cookie authenticated API")
	}
	w = editorialRequest(t, server, reporter, "POST", "/studio/board", url.Values{"title": {"New idea"}, "stage": {"idea"}, "assignee": {"reporter"}})
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = editorialRequest(t, server, reporter, "POST", "/studio/board/"+c.ID+"/move", url.Values{"version": {c.ETag()}, "stage": {"assigned"}})
	if w.Code != 422 {
		t.Fatal("unassigned pitch moved")
	}
	// A browser mutation without CSRF cannot create a card.
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, reporter)
	r := httptest.NewRequest("POST", "/studio/board", strings.NewReader("title=Forged&stage=idea"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, cookie := range cookie.Result().Cookies() {
		r.AddCookie(cookie)
	}
	result := httptest.NewRecorder()
	server.Routes().ServeHTTP(result, r)
	if result.Code != http.StatusBadRequest {
		t.Fatal("CSRF missing", result.Code)
	}
	if public, _ := store.List(context.Background(), false); len(public) != 0 {
		t.Fatal("pitches in public feed")
	}
}

func TestStoryBoardPostgresConversionRollback(t *testing.T) {
	store := sessionTestStore(t)
	ctx := context.Background()
	user := editorialUser("reporter", "insider-reporter")
	c := storyTestCard(t, store, user, "Rollback pitch")
	_, err := store.pool.Exec(ctx, `CREATE FUNCTION fail_story_link() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'injected linking failure'; END; $$ LANGUAGE plpgsql; CREATE TRIGGER fail_story_link BEFORE UPDATE ON insider_stories FOR EACH ROW EXECUTE FUNCTION fail_story_link()`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateStoryDraft(ctx, c.ID, user, c.ETag()); err == nil {
		t.Fatal("injected failure succeeded")
	}
	items, _ := store.List(ctx, true)
	if len(items) != 0 {
		t.Fatal("orphan draft committed")
	}
	after, _ := store.Story(ctx, c.ID)
	if after.ETag() != c.ETag() {
		t.Fatal("failed conversion changed card")
	}
	if _, err := store.pool.Exec(ctx, `DROP TRIGGER fail_story_link ON insider_stories`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateStoryDraft(ctx, c.ID, user, c.ETag()); err != nil {
		t.Fatal("retry failed", err)
	}
}
