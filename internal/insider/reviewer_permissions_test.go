package insider

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testReviewerSaveBoundary(t *testing.T, store Store) {
	ctx := context.Background()
	owner := editorialUser("owner", "insider-reporter")
	reviewer := editorialUser("reviewer", "insider-reporter")
	other := editorialUser("other", "insider-reporter")
	other.Name = reviewer.Name // Display names never establish ownership.
	p := defaultPublicationTemplate().Content.Draft(owner)
	p.Slug = "reviewer-permissions"
	if err := store.SaveEditorial(ctx, p, owner, time.Time{}); err != nil {
		t.Fatal(err)
	}
	mutations := []func(*Publication){
		func(p *Publication) { p.Title = "Unapproved" },
		func(p *Publication) { p.HTML = "Unapproved HTML" },
		func(p *Publication) { p.Access = AccessMembers },
		func(p *Publication) { p.Slug = "changed" },
		func(p *Publication) { p.Status = StatusReview },
		func(p *Publication) { p.PublishAt = pointerTime(time.Now().Add(time.Hour)) },
	}
	for _, mutate := range mutations {
		forged := clonePublication(p)
		mutate(forged)
		if err := store.SaveEditorial(ctx, forged, reviewer, p.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
			t.Fatal("direct reviewer mutation allowed", err)
		}
		forged.PendingRevision = clonePublication(p)
		forged.RevisionAuthorID = reviewer.PersonID
		if err := store.SaveEditorial(ctx, forged, reviewer, p.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
			t.Fatal("canonical mutation hidden inside proposal", err)
		}
	}
	// A legacy proposal can still be saved and edited by its own author.
	p.PendingRevision = clonePublication(p)
	p.PendingRevision.Title = "Pending proposal"
	p.RevisionAuthor, p.RevisionAuthorID = reviewer.Name, reviewer.PersonID
	if err := store.SaveEditorial(ctx, p, reviewer, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	p, err := store.GetByID(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.RevisionAuthorID != reviewer.PersonID {
		t.Fatal("proposal ownership did not persist")
	}
	forged := clonePublication(p)
	forged.PendingRevision.Title = "Hijacked proposal"
	forged.RevisionAuthorID = other.PersonID
	if err = store.SaveEditorial(ctx, forged, other, p.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("reviewer overwrote another proposal", err)
	}
	p.PendingRevision.Title = "Updated own proposal"
	if err = store.SaveEditorial(ctx, p, reviewer, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	apply := publicationForEditing(p)
	apply.PendingRevision = nil
	apply.RevisionAuthor = ""
	apply.RevisionAuthorID = ""
	if err = store.SaveEditorial(ctx, apply, reviewer, p.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("reviewer self-approved", err)
	}
	if err = store.SaveEditorial(ctx, apply, owner, p.UpdatedAt); err != nil {
		t.Fatal("author approval failed", err)
	}
	saved, _ := store.GetByID(ctx, p.ID)
	if saved.Title != "Updated own proposal" || saved.PendingRevision != nil || saved.RevisionAuthorID != "" {
		t.Fatal("approval did not clear private proposal ownership")
	}
}
func TestReviewerSaveBoundaryMemory(t *testing.T)   { testReviewerSaveBoundary(t, NewMemoryStore()) }
func TestReviewerSaveBoundaryPostgres(t *testing.T) { testReviewerSaveBoundary(t, sessionTestStore(t)) }

func TestReviewerSuggestionOnlyHTTP(t *testing.T) {
	server, store, p, _ := editorialFixture(t)
	for _, reviewer := range []*User{editorialUser("contributor", "insider-contributor"), editorialUser("another-reporter", "insider-reporter")} {
		page := editorialRequest(t, server, reviewer, "GET", "/studio/articles/owned/edit", nil)
		if page.Code != 200 || strings.Contains(page.Body.String(), `name="edit_mode" value="edit"`) || strings.Contains(page.Body.String(), `<option value="edit">`) || !strings.Contains(page.Body.String(), `name="edit_mode" value="suggest"`) || !strings.Contains(page.Body.String(), ">Submit suggestion</button>") {
			t.Fatal("reviewer offered direct editing", page.Code)
		}
		form := editorialForm(p, "draft")
		form.Set("edit_mode", "edit")
		if w := editorialRequest(t, server, reviewer, "POST", "/studio/articles/owned", form); w.Code != 403 {
			t.Fatal("forged Editing bypassed review", w.Code)
		}
		form.Del("edit_mode")
		if w := editorialRequest(t, server, reviewer, "POST", "/studio/articles/owned", form); w.Code != 303 {
			t.Fatal("default save did not suggest", w.Code, w.Body.String())
		}
		saved, _ := store.GetByID(context.Background(), p.ID)
		if saved.Title != p.Title || !saved.UpdatedAt.Equal(p.UpdatedAt) {
			t.Fatal("suggestion changed canonical draft")
		}
	}
	review, _ := store.DraftReview(context.Background(), p.ID, editorialUser("reporter", "insider-reporter"))
	if len(review.Suggestions) != 2 || review.Suggestions[0].Author.ID == review.Suggestions[1].Author.ID {
		t.Fatal("reviewers did not keep their own changes")
	}
	for _, author := range []*User{editorialUser("reporter", "insider-reporter"), editorialUser("editor", "insider-editor")} {
		page := editorialRequest(t, server, author, "GET", "/studio/articles/owned/edit", nil)
		if page.Code != 200 || !strings.Contains(page.Body.String(), `<select form="publication-editor" name="edit_mode" data-edit-mode>`) || !strings.Contains(page.Body.String(), `<option value="edit">Edit draft</option>`) {
			t.Fatal("author/editor cannot edit")
		}
	}
	// A pending legacy revision must not expose approval or editing to another reviewer.
	p.PendingRevision = clonePublication(p)
	p.PendingRevision.Title = "Private pending"
	p.RevisionAuthorID = "somebody-else"
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	reviewer := editorialUser("contributor", "insider-contributor")
	page := editorialRequest(t, server, reviewer, "GET", "/studio/articles/owned/edit", nil)
	if strings.Contains(page.Body.String(), `name="action" value="approve"`) || !strings.Contains(page.Body.String(), `<fieldset class="editor-writing-fields" disabled>`) {
		t.Fatal("reviewer can edit/approve another revision")
	}
	form := editorialForm(p, "draft")
	if w := editorialRequest(t, server, reviewer, "POST", "/studio/articles/owned", form); w.Code != 403 {
		t.Fatal("another pending revision edited", w.Code)
	}
	for _, who := range []*User{reviewer, editorialUser("unrelated", "insider-reporter")} {
		for _, action := range []string{"approve", "discard"} {
			if w := editorialRequest(t, server, who, "POST", "/studio/articles/owned/review", url.Values{"action": {action}, "version": {p.UpdatedAt.Format(time.RFC3339Nano)}}); w.Code != 403 {
				t.Fatal("reviewer decided legacy revision", w.Code)
			}
		}
	}
}
