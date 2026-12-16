package insider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func editorialFixture(t *testing.T) (*Server, *MemoryStore, *Publication, *Publication) {
	t.Helper()
	owned := testPublication()
	owned.ID, owned.Slug, owned.Title = "owned", "owned-story", "Assigned draft"
	owned.Kind, owned.Media, owned.Status, owned.Access = KindArticle, nil, StatusDraft, AccessPublic
	owned.PodcastGUID = ""
	owned.PublishAt, owned.PublishedAt, owned.PublicAt, owned.EmailSendAt = nil, nil, nil, nil
	owned.Authors = []Author{{PersonID: "reporter", Name: "Reporter"}}
	owned.Contributors = []Author{{PersonID: "contributor", Name: "Contributor"}}
	owned.Destinations = []Destination{DestinationWeb}
	other := clonePublication(owned)
	other.ID, other.Slug, other.Title = "other", "other-story", "Unassigned secret draft"
	other.Authors = []Author{{PersonID: "other-reporter", Name: "Other reporter"}}
	other.Contributors = nil
	store := NewMemoryStore()
	for _, publication := range []*Publication{owned, other} {
		if err := store.Save(context.Background(), publication); err != nil {
			t.Fatal(err)
		}
	}
	server := NewServer(ServerConfig{BaseURL: "http://example.test", DemoMode: true}, store, log.New(io.Discard, "", 0))
	return server, store, owned, other
}

func editorialUser(id, role string) *User {
	return &User{Author: Author{PersonID: id, Name: id}, Roles: []string{role}, Email: id + "@example.test"}
}

func editorialRequest(t *testing.T, server *Server, user *User, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, user)
	probe := httptest.NewRequest("GET", "/", nil)
	for _, value := range cookie.Result().Cookies() {
		probe.AddCookie(value)
	}
	_, csrf := server.sessions.Current(probe)
	if form == nil {
		form = url.Values{}
	}
	form.Set("csrf", csrf)
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, value := range cookie.Result().Cookies() {
		request.AddCookie(value)
	}
	recorder := httptest.NewRecorder()
	server.Routes().ServeHTTP(recorder, request)
	return recorder
}

func editorialForm(publication *Publication, action string) url.Values {
	return url.Values{"title": {"Revised title"}, "slug": {publication.Slug}, "markdown": {"## Revised\n\nUpdated reporting."}, "dek": {"Revised summary"}, "kind": {"article"}, "series": {string(publication.Series)}, "access": {"public"}, "action": {action}, "version": {publication.UpdatedAt.Format(time.RFC3339Nano)}}
}

func TestEditorialContributorAssignmentBoundary(t *testing.T) {
	server, store, owned, other := editorialFixture(t)
	contributor := editorialUser("contributor", "insider-contributor")
	listing := editorialRequest(t, server, contributor, "GET", "/studio", nil)
	if listing.Code != 200 || !strings.Contains(listing.Body.String(), owned.Title) || strings.Contains(listing.Body.String(), other.Title) || strings.Contains(listing.Body.String(), `href="/studio/articles/new"`) {
		t.Fatalf("contributor listing: %d %s", listing.Code, listing.Body.String())
	}
	for _, suffix := range []string{"/edit", "/email", "/nostr-signing"} {
		if got := editorialRequest(t, server, contributor, "GET", "/studio/articles/owned"+suffix, nil); got.Code != 200 {
			t.Fatalf("assigned %s: %d %s", suffix, got.Code, got.Body.String())
		}
		if got := editorialRequest(t, server, contributor, "GET", "/studio/articles/other"+suffix, nil); got.Code != 404 || strings.Contains(got.Body.String(), other.Title) {
			t.Fatalf("unassigned %s exposed: %d", suffix, got.Code)
		}
	}
	for _, path := range []string{"/studio/articles", "/studio/articles/owned/publish", "/studio/articles/owned/nostr-signing", "/studio/articles/owned/deliveries/email/cancel", "/studio/articles/owned/review"} {
		if got := editorialRequest(t, server, contributor, "POST", path, editorialForm(owned, "schedule")); got.Code != 403 {
			t.Fatalf("contributor mutation %s: %d %s", path, got.Code, got.Body.String())
		}
	}
	if got := editorialRequest(t, server, contributor, "POST", "/studio/articles/owned", editorialForm(owned, "schedule")); got.Code != 403 {
		t.Fatalf("contributor schedule: %d", got.Code)
	}
	assignment := editorialForm(owned, "draft")
	assignment.Set("contributors_present", "1")
	if got := editorialRequest(t, server, contributor, "POST", "/studio/articles/owned", assignment); got.Code != 403 {
		t.Fatalf("self-assignment mutation: %d", got.Code)
	}
	if got := editorialRequest(t, server, contributor, "POST", "/studio/articles/other", editorialForm(other, "review")); got.Code != 404 {
		t.Fatalf("unassigned save: %d", got.Code)
	}
	form := editorialForm(owned, "review")
	form.Set("publish_at", "2099-01-01T12:00")
	form.Set("public_at", "2099-01-01T12:00")
	form.Set("email_send_at", "2099-01-01T12:00")
	if got := editorialRequest(t, server, contributor, "POST", "/studio/articles/owned", form); got.Code != 303 {
		t.Fatalf("assigned edit: %d %s", got.Code, got.Body.String())
	}
	updated, _ := store.GetByID(context.Background(), owned.ID)
	if updated.Title != owned.Title || updated.Status != StatusDraft || !updated.UpdatedAt.Equal(owned.UpdatedAt) || updated.PublishAt != nil || updated.PublicAt != nil || updated.EmailSendAt != nil {
		t.Fatalf("contributor edit changed schedule: %#v", updated)
	}
	review, err := store.DraftReview(context.Background(), owned.ID, contributor)
	if err != nil || len(review.Suggestions) != 1 || review.Suggestions[0].Proposed.Title != "Revised title" {
		t.Fatal("contributor edit was not saved as a suggestion", err)
	}
	updated.Contributors = nil
	if err := store.Save(context.Background(), updated); err != nil {
		t.Fatal(err)
	}
	if got := editorialRequest(t, server, contributor, "GET", "/studio/articles/owned/edit", nil); got.Code != 404 {
		t.Fatalf("revoked contributor retained access: %d", got.Code)
	}
}

func TestEditorialReporterSchedulesOnlyOwnedPosts(t *testing.T) {
	server, store, owned, other := editorialFixture(t)
	reporter := editorialUser("reporter", "insider-reporter")
	listing := editorialRequest(t, server, reporter, "GET", "/studio", nil)
	if !strings.Contains(listing.Body.String(), other.Title) {
		t.Fatal("reporter cannot see all posts")
	}
	if got := editorialRequest(t, server, reporter, "POST", "/studio/articles/other", editorialForm(other, "review")); got.Code != 303 {
		t.Fatalf("reporter cannot edit other post: %d %s", got.Code, got.Body.String())
	}
	other, _ = store.GetByID(context.Background(), other.ID)
	form := editorialForm(other, "schedule")
	form.Set("publish_at", "2099-01-01T12:00")
	if got := editorialRequest(t, server, reporter, "POST", "/studio/articles/other", form); got.Code != 403 {
		t.Fatalf("reporter scheduled someone else's post: %d", got.Code)
	}
	if got := editorialRequest(t, server, reporter, "POST", "/studio/articles/other/publish", nil); got.Code != 403 {
		t.Fatalf("reporter published someone else's post: %d", got.Code)
	}
	form = editorialForm(owned, "schedule")
	form.Set("publish_at", "2099-01-01T12:00")
	if got := editorialRequest(t, server, reporter, "POST", "/studio/articles/owned", form); got.Code != 303 {
		t.Fatalf("reporter schedule own: %d %s", got.Code, got.Body.String())
	}
	updated, _ := store.GetByID(context.Background(), owned.ID)
	if updated.Status != StatusScheduled {
		t.Fatal("own story was not scheduled")
	}
	form.Set("slug", "brand-new-story")
	if got := editorialRequest(t, server, reporter, "POST", "/studio/articles", form); got.Code != 303 {
		t.Fatalf("reporter create scheduled story: %d %s", got.Code, got.Body.String())
	}
	if got := editorialRequest(t, server, editorialUser("editor", "insider-editor"), "POST", "/studio/articles/other", editorialForm(other, "review")); got.Code != 303 {
		t.Fatalf("editor update: %d", got.Code)
	}
}

func TestEditorialLiveChangesWaitForReview(t *testing.T) {
	for _, state := range []PublicationStatus{StatusScheduled, StatusPublished} {
		t.Run(string(state), func(t *testing.T) {
			server, store, owned, _ := editorialFixture(t)
			owned.Status = state
			owned.PublishAt = pointerTime(time.Now().Add(time.Hour))
			if state == StatusPublished {
				owned.PublishedAt = pointerTime(time.Now().Add(-time.Hour))
			}
			if err := store.Save(context.Background(), owned); err != nil {
				t.Fatal(err)
			}
			contributor := editorialUser("contributor", "insider-contributor")
			if got := editorialRequest(t, server, contributor, "POST", "/studio/articles/owned", editorialForm(owned, "review")); got.Code != 303 {
				t.Fatalf("revision save: %d %s", got.Code, got.Body.String())
			}
			pending, _ := store.GetByID(context.Background(), owned.ID)
			if pending.Title != owned.Title || pending.Status != state || pending.PendingRevision == nil || pending.PendingRevision.Title != "Revised title" {
				t.Fatalf("live post changed before approval: %#v", pending)
			}
			body, _ := json.Marshal(pending)
			if strings.Contains(string(body), "Revised title") || strings.Contains(string(body), "contributor") {
				t.Fatal("private revision or assignment leaked in public JSON")
			}
			form := url.Values{"action": {"approve"}, "version": {pending.UpdatedAt.Format(time.RFC3339Nano)}}
			if got := editorialRequest(t, server, contributor, "POST", "/studio/articles/owned/review", form); got.Code != 403 {
				t.Fatalf("contributor self-approved: %d", got.Code)
			}
			if got := editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/articles/owned/review", form); got.Code != 303 {
				t.Fatalf("reporter approval: %d %s", got.Code, got.Body.String())
			}
			approved, _ := store.GetByID(context.Background(), owned.ID)
			if approved.Title != "Revised title" || approved.PendingRevision != nil {
				t.Fatal("approved revision not applied")
			}
			if state == StatusPublished && approved.Status != StatusPublished {
				t.Fatal("approval unpublished live post")
			}
			if state == StatusScheduled && (approved.Status != StatusScheduled || !equalOptionalTime(approved.PublishAt, owned.PublishAt)) {
				t.Fatal("scheduled edit lost its publishing time")
			}
		})
	}
}

func TestEditorialSaveRejectsRevocationAndStaleVersions(t *testing.T) {
	_, store, owned, _ := editorialFixture(t)
	stale := clonePublication(owned)
	owned.Contributors = nil
	if err := store.Save(context.Background(), owned); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEditorial(context.Background(), stale, editorialUser("contributor", "insider-contributor"), stale.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatalf("revoked assignment restored: %v", err)
	}
	if err := store.SaveEditorial(context.Background(), stale, editorialUser("reporter", "insider-reporter"), stale.UpdatedAt); !errors.Is(err, ErrEditorialConflict) {
		t.Fatalf("stale save accepted: %v", err)
	}
	if err := store.PublishNow(context.Background(), stale); !errors.Is(err, ErrEditorialConflict) {
		t.Fatalf("stale publication overwrote a concurrent edit: %v", err)
	}
}

func TestPostgresEditorialAssignmentsAndRevisions(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := openTestPostgres(t, ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	_, _, publication, _ := editorialFixture(t)
	publication.ID = ""
	if err := store.SaveEditorial(ctx, publication, editorialUser("reporter", "insider-reporter"), time.Time{}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.GetByID(ctx, publication.ID)
	if err != nil || len(loaded.Contributors) != 1 {
		t.Fatalf("assignment round trip: %#v %v", loaded, err)
	}
	expected := loaded.UpdatedAt
	loaded.PendingRevision = clonePublication(loaded)
	loaded.PendingRevision.Title = "Private revision"
	loaded.RevisionAuthor = "contributor"
	loaded.RevisionAuthorID = "contributor"
	if err := store.SaveEditorial(ctx, loaded, editorialUser("contributor", "insider-contributor"), expected); err != nil {
		t.Fatal(err)
	}
	loaded, err = store.GetByID(ctx, publication.ID)
	if err != nil || loaded.PendingRevision == nil || loaded.PendingRevision.Title != "Private revision" || loaded.RevisionAuthorID != "contributor" {
		t.Fatalf("revision round trip: %#v %v", loaded, err)
	}
	stale := clonePublication(loaded)
	loaded.Contributors = nil
	if err := store.SaveEditorial(ctx, loaded, editorialUser("reporter", "insider-reporter"), loaded.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEditorial(ctx, stale, editorialUser("contributor", "insider-contributor"), stale.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatalf("database accepted revoked assignment: %v", err)
	}
	if err := store.PublishNow(ctx, stale); !errors.Is(err, ErrEditorialConflict) {
		t.Fatalf("database accepted stale publication: %v", err)
	}
}
