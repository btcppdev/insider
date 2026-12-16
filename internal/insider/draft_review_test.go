package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func testDraftReview(t *testing.T, store Store) {
	ctx := context.Background()
	owner := editorialUser("reporter", "insider-reporter")
	reviewer := editorialUser("contributor", "insider-contributor")
	editor := editorialUser("editor", "insider-editor")
	p := defaultPublicationTemplate().Content.Draft(owner)
	p.Slug, p.Markdown = "review-test", "Opening\n\nMiddle\n\nClosing"
	p.Contributors = []Author{reviewer.Author}
	if err := store.SaveEditorial(ctx, p, owner, time.Time{}); err != nil {
		t.Fatal(err)
	}
	original := draftContent(p)
	command := func(user *User, cmd DraftReviewCommand) (*Publication, *DraftReview, error) {
		return store.UpdateDraftReview(ctx, p.ID, user, cmd)
	}
	proposed := original
	proposed.Markdown = "Suggested opening\n\nMiddle\n\nClosing"
	unchanged, state, err := command(reviewer, DraftReviewCommand{Action: "suggest", PublicationVersion: p.UpdatedAt, Content: proposed, Note: "Explain the opening"})
	if err != nil {
		t.Fatal(err)
	}
	if draftContent(unchanged) != original || !unchanged.UpdatedAt.Equal(p.UpdatedAt) || len(state.Suggestions) != 1 || len(state.Versions) != 1 {
		t.Fatal("suggestion mutated draft", unchanged, state)
	}
	suggestion := state.Suggestions[0]
	accept := DraftReviewCommand{Action: "accept", ID: suggestion.ID, Version: 1, PublicationVersion: p.UpdatedAt}
	for _, u := range []*User{reviewer, editorialUser("other", "insider-reporter")} {
		if _, _, err = command(u, accept); !errors.Is(err, ErrEditorialForbidden) {
			t.Fatal("reviewer applied changes", err)
		}
	}
	// An independent edit is retained when the original author accepts the proposal.
	p.Markdown = "Opening\n\nMiddle\n\nEdited closing"
	if err = store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, _, err = command(owner, accept); !errors.Is(err, ErrEditorialConflict) {
		t.Fatal("stale approval succeeded", err)
	}
	accept.PublicationVersion = p.UpdatedAt
	p, state, err = command(owner, accept)
	if err != nil {
		t.Fatal(err)
	}
	if p.Markdown != "Suggested opening\n\nMiddle\n\nEdited closing" || state.Suggestions[0].State != "accepted" || len(state.Versions) != 3 || state.Versions[2].Actor.ID != owner.PersonID || state.Versions[2].SuggestionID != suggestion.ID {
		t.Fatal("merge or attribution failed", p, state)
	}
	if _, _, err = command(owner, accept); !errors.Is(err, ErrEditorialConflict) {
		t.Fatal("accepted twice", err)
	}
	// Return values cannot mutate persisted history.
	state.Versions[0].Content.Title = "Corrupted"
	state, _ = store.DraftReview(ctx, p.ID, owner)
	if state.Versions[0].Content != original {
		t.Fatal("history aliased")
	}
	// Comments attach to exact text and keep their attribution; only the author or owner/editor resolves.
	_, state, err = command(reviewer, DraftReviewCommand{Action: "comment", Field: "markdown", Quote: "Suggested opening", Body: "Can we cite this?"})
	if err != nil {
		t.Fatal(err)
	}
	root := state.Comments[0]
	if _, _, err = command(owner, DraftReviewCommand{Action: "comment", Quote: "not in draft", Field: "markdown", Body: "Bad anchor"}); !errors.Is(err, ErrDraftReviewConflict) {
		t.Fatal("invalid quote", err)
	}
	_, state, err = command(owner, DraftReviewCommand{Action: "comment", ThreadID: root.ID, Body: "Added a source."})
	if err != nil {
		t.Fatal(err)
	}
	if state.Comments[1].ThreadID != root.ID || state.Comments[1].Author.ID != owner.PersonID {
		t.Fatal("reply not attributed")
	}
	if _, _, err = command(editorialUser("other", "insider-reporter"), DraftReviewCommand{Action: "resolve", ID: root.ID}); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("unrelated reporter resolved thread", err)
	}
	_, state, err = command(reviewer, DraftReviewCommand{Action: "resolve", ID: root.ID})
	if err != nil || !state.Comments[0].Resolved {
		t.Fatal(err)
	}
	// Restore is a new writing revision and preserves the publication's identity/settings.
	oldID := state.Versions[0].ID
	p.Access = AccessMembers
	p.Tags = []string{"kept"}
	if err = store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	restore := DraftReviewCommand{Action: "restore", ID: oldID, PublicationVersion: p.UpdatedAt}
	if _, _, err = command(reviewer, restore); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("contributor restored", err)
	}
	p, state, err = command(editor, restore)
	if err != nil {
		t.Fatal(err)
	}
	if draftContent(p) != original || p.Access != AccessMembers || p.Slug != "review-test" || p.Tags[0] != "kept" || p.Authors[0].PersonID != owner.PersonID || len(state.Versions) != 4 || state.Versions[3].Actor.ID != editor.PersonID {
		t.Fatal("restore lost history/metadata", p, state)
	}
	// Two reviewers retain separate suggestions; overlapping approval fails atomically.
	proposed = original
	proposed.Title = "Proposed headline"
	_, state, err = command(reviewer, DraftReviewCommand{Action: "suggest", PublicationVersion: p.UpdatedAt, Content: proposed})
	if err != nil {
		t.Fatal(err)
	}
	conflict := state.Suggestions[len(state.Suggestions)-1]
	proposed.Subtitle = "Second opinion"
	_, state, err = command(editor, DraftReviewCommand{Action: "suggest", PublicationVersion: p.UpdatedAt, Content: proposed})
	if err != nil || len(state.Suggestions) != 3 {
		t.Fatal(err, state)
	}
	p.Title = "Owner's new headline"
	if err = store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, _, err = command(owner, DraftReviewCommand{Action: "accept", ID: conflict.ID, Version: 1, PublicationVersion: p.UpdatedAt}); !errors.Is(err, ErrDraftReviewConflict) {
		t.Fatal("overlap was overwritten", err)
	}
	persisted, _ := store.GetByID(ctx, p.ID)
	state, _ = store.DraftReview(ctx, p.ID, owner)
	if persisted.Title != p.Title || state.suggestion(conflict.ID).State != "open" {
		t.Fatal("failed merge partially saved")
	}

	// Updating a proposal invalidates an earlier approval; only its author can rebase.
	updated := DraftReviewCommand{Action: "rebase_suggestion", ID: conflict.ID, Version: 1, PublicationVersion: p.UpdatedAt, Content: proposed}
	if _, _, err = command(owner, updated); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("owner rewrote reviewer proposal", err)
	}
	_, state, err = command(reviewer, updated)
	if err != nil {
		t.Fatal(err)
	}
	if state.suggestion(conflict.ID).Base.Title != p.Title || state.suggestion(conflict.ID).Version != 2 {
		t.Fatal("rebase did not refresh comparison")
	}
	if _, _, err = command(owner, DraftReviewCommand{Action: "accept", ID: conflict.ID, Version: 1, PublicationVersion: p.UpdatedAt}); !errors.Is(err, ErrEditorialConflict) {
		t.Fatal("unseen suggestion version approved", err)
	}
	// Revoking assignment immediately blocks all review reads and writes.
	p.Contributors = nil
	if err = store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DraftReview(ctx, p.ID, reviewer); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("revoked reader retained history", err)
	}
	if _, _, err = command(reviewer, DraftReviewCommand{Action: "comment", Body: "Should fail"}); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("revoked reader wrote comment", err)
	}
	p.Status = StatusScheduled
	p.PublishAt = pointerTime(time.Now().Add(time.Hour))
	if err = store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if restored, _, err := command(owner, DraftReviewCommand{Action: "restore", ID: oldID, PublicationVersion: p.UpdatedAt}); err != nil || restored.Status != StatusScheduled || !equalOptionalTime(restored.PublishAt, p.PublishAt) {
		t.Fatal("restoring scheduled writing lost the schedule", err)
	}
}
func TestDraftReviewMemory(t *testing.T)   { testDraftReview(t, NewMemoryStore()) }
func TestDraftReviewPostgres(t *testing.T) { testDraftReview(t, sessionTestStore(t)) }

func TestDraftReviewDiffAndMerge(t *testing.T) {
	if diff := draftDiff(DraftContent{Markdown: "First\r\n\r\nLast"}, DraftContent{Markdown: "First\n\nLast"}); len(diff) != 0 {
		t.Fatal("browser newline normalization appeared as an edit", diff)
	}
	rng := rand.New(rand.NewSource(19))
	for n := 0; n < 2000; n++ {
		a, b := make([]string, rng.Intn(12)), make([]string, rng.Intn(12))
		for i := range a {
			a[i] = string(rune('a' + rng.Intn(5)))
		}
		for i := range b {
			b[i] = string(rune('a' + rng.Intn(5)))
		}
		result := []string{}
		pos := 0
		for _, edit := range draftEdits(a, b) {
			result = append(result, a[pos:edit.Start]...)
			result = append(result, edit.Lines...)
			pos = edit.End
		}
		result = append(result, a[pos:]...)
		if !slices.Equal(result, b) {
			t.Fatalf("diff reconstruction %q -> %q gave %q", a, b, result)
		}
	}
	for _, tc := range []struct {
		base, a, b, want string
		conflict         bool
	}{
		{"a\n\nb\n\nc", "A\n\nb\n\nc", "a\n\nb\n\nC", "A\n\nb\n\nC", false},
		{"a", "b", "b", "b", false}, {"a", "b", "c", "", true},
		{"a\nb", "a\nx\nb", "a\ny\nb", "", true},
		{"a\nb\nc", "a\nc", "a\nB\nc", "", true},
	} {
		v, err := mergeDraftText(tc.base, tc.a, tc.b)
		if tc.conflict {
			if !errors.Is(err, ErrDraftReviewConflict) {
				t.Fatal(tc, v, err)
			}
		} else if err != nil || v != tc.want {
			t.Fatal(tc, v, err)
		}
	}
	large := strings.Repeat("a\n", 1100)
	changed := strings.Repeat("b\n", 1100)
	diff := draftDiff(DraftContent{Markdown: large}, DraftContent{Markdown: changed})
	if len(diff) != 1 || len(diff[0].Lines) != 2201 {
		t.Fatal("large diff fallback lost lines")
	}
}

func TestDraftReviewHTTP(t *testing.T) {
	server, store, p, other := editorialFixture(t)
	var logs bytes.Buffer
	server.logger.SetOutput(&logs)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	contributor := editorialUser("contributor", "insider-contributor")
	form := editorialForm(p, "draft")
	form.Set("edit_mode", "suggest")
	w := editorialRequest(t, server, contributor, "POST", "/studio/articles/owned", form)
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "/reviews?") {
		t.Fatal(w.Code, w.Body.String())
	}
	current, _ := store.GetByID(context.Background(), p.ID)
	if current.Title != p.Title {
		t.Fatal("suggest mode overwrote writing")
	}
	state, _ := store.DraftReview(context.Background(), p.ID, contributor)
	id := state.Suggestions[0].ID
	w = editorialRequest(t, server, contributor, "GET", "/studio/articles/owned/reviews?suggestion="+id, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Revised title") || strings.Contains(w.Body.String(), `name="action" value="accept"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	owner := editorialUser("reporter", "insider-reporter")
	w = editorialRequest(t, server, owner, "GET", "/studio/articles/owned/edit", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "1 pending") {
		t.Fatal("owner cannot see pending suggestion count", w.Code)
	}
	for _, path := range []string{"/studio/articles/owned/reviews?suggestion=" + id, "/studio/articles/owned/reviews?version=" + state.Versions[0].ID} {
		w = editorialRequest(t, server, owner, "GET", path, nil)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w = editorialRequest(t, server, contributor, "GET", "/studio/articles/"+other.ID+"/reviews", nil)
	if w.Code != 404 || strings.Contains(w.Body.String(), other.Title) {
		t.Fatal("unassigned history leaked", w.Code)
	}
	comment := url.Values{"action": {"comment"}, "body": {"<script>alert('xss')</script>"}}
	if w = editorialRequest(t, server, contributor, "POST", "/studio/articles/owned/reviews", comment); w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = editorialRequest(t, server, owner, "GET", "/studio/articles/owned/reviews", nil)
	if strings.Contains(w.Body.String(), "<script>alert('xss')</script>") || !strings.Contains(w.Body.String(), "&lt;script&gt;") {
		t.Fatal("comment not escaped")
	}
	// Missing CSRF cannot create a review, even with a valid session.
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, owner)
	r := httptest.NewRequest("POST", "/studio/articles/owned/reviews", strings.NewReader("action=comment&body=bad"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookie.Result().Cookies() {
		r.AddCookie(c)
	}
	w = httptest.NewRecorder()
	server.Routes().ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatal("CSRF allowed", w.Code)
	}
}

func TestDraftReviewInlineCommentContext(t *testing.T) {
	server, store, p, _ := editorialFixture(t)
	ctx := context.Background()
	owner := editorialUser("reporter", "insider-reporter")
	reviewer := editorialUser("contributor", "insider-contributor")
	proposed := draftContent(p)
	proposed.Title = "A more specific headline"
	_, review, err := store.UpdateDraftReview(ctx, p.ID, reviewer, DraftReviewCommand{Action: "suggest", PublicationVersion: p.UpdatedAt, Content: proposed})
	if err != nil {
		t.Fatal(err)
	}
	suggestion := review.Suggestions[0]
	// The review page opens an actionable suggestion without a second selection.
	w := editorialRequest(t, server, owner, "GET", "/studio/articles/owned/reviews", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), proposed.Title) || !strings.Contains(w.Body.String(), `name="action" value="accept"`) {
		t.Fatal("pending suggestion was not opened", w.Code, w.Body.String())
	}
	// Editor comments stay on the draft even when there are pending suggestions.
	w = editorialRequest(t, server, reviewer, "POST", "/studio/articles/owned/reviews", url.Values{
		"action": {"comment"}, "comment_context": {"draft"}, "body": {"Check this passage"}, "field": {"markdown"}, "quote": {p.Markdown},
	})
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "comments=1") {
		t.Fatal("draft discussion context lost", w.Code, w.Body.String())
	}
	w = editorialRequest(t, server, reviewer, "GET", w.Header().Get("Location"), nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Check this passage") || strings.Contains(w.Body.String(), `name="suggestion_id"`) {
		t.Fatal("inline refresh attached the next comment to a suggestion", w.Code, w.Body.String())
	}
	current, _ := store.GetByID(ctx, p.ID)
	if draftContent(current) != draftContent(p) || !current.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal("comment changed the editor's saved version")
	}
	review, _ = store.DraftReview(ctx, p.ID, reviewer)
	comment := review.Comments[0]
	if comment.SuggestionID != "" || comment.Quote != p.Markdown {
		t.Fatal("comment lost its draft anchor")
	}
	_, review, err = store.UpdateDraftReview(ctx, p.ID, reviewer, DraftReviewCommand{Action: "resolve", ID: comment.ID})
	if err != nil {
		t.Fatal(err)
	}
	view := draftReviewView(p, reviewer, review)
	if len(view.Threads) != 0 || len(view.ResolvedThreads) != 1 || view.OpenSuggestions != 1 {
		t.Fatal("resolved comment stayed in active discussion")
	}
	w = editorialRequest(t, server, reviewer, "GET", "/studio/articles/owned/edit", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `class="resolved-comments"`) || !strings.Contains(w.Body.String(), "Check this passage") || strings.Contains(w.Body.String(), `name="action" value="accept"`) {
		t.Fatal("editor discussion lost permissions or resolved history", w.Code, w.Body.String())
	}
	// A comment on a suggestion retains that context after the inline refresh.
	w = editorialRequest(t, server, reviewer, "POST", "/studio/articles/owned/reviews", url.Values{
		"action": {"comment"}, "suggestion_id": {suggestion.ID}, "body": {"Suggested headline note"}, "field": {"title"}, "quote": {proposed.Title},
	})
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "suggestion="+suggestion.ID) {
		t.Fatal("suggestion discussion context lost", w.Code, w.Body.String())
	}
	w = editorialRequest(t, server, reviewer, "POST", "/studio/articles/owned/reviews", url.Values{
		"action": {"comment"}, "field": {"title"}, "quote": {"Unsaved headline"}, "body": {"Keep my comment"},
	})
	if w.Code != 409 || !strings.Contains(w.Body.String(), "remove the quote") {
		t.Fatal("missing actionable feedback for unsaved text", w.Code, w.Body.String())
	}
}

func TestDraftReviewAPI(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	view, _ := apiTestCreate(t, server, "reporter", "Review API")
	p, _ := store.GetByID(context.Background(), view.ID)
	path := "/api/v1/publications/" + p.ID + "/reviews"
	cmd := DraftReviewCommand{Action: "suggest", PublicationVersion: p.UpdatedAt, Content: DraftContent{Title: "Suggested API title", Markdown: p.Markdown}}
	body, _ := json.Marshal(cmd)
	if w := apiTestRequest(t, server, "read-only", "POST", path, string(body), ""); w.Code != 403 {
		t.Fatal("read-only review write", w.Code)
	}
	w := apiTestRequest(t, server, "other", "POST", path, string(body), "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	state, _ := store.DraftReview(context.Background(), p.ID, editorialUser("reporter", "insider-reporter"))
	cmd = DraftReviewCommand{Action: "accept", ID: state.Suggestions[0].ID, Version: 1, PublicationVersion: p.UpdatedAt}
	body, _ = json.Marshal(cmd)
	if w = apiTestRequest(t, server, "other", "POST", path, string(body), ""); w.Code != 403 {
		t.Fatal("unowned approval", w.Code)
	}
	if w = apiTestRequest(t, server, "reporter", "POST", path, string(body), ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = apiTestRequest(t, server, "read-only", "GET", path, "", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Suggested API title") {
		t.Fatal(w.Code, w.Body.String())
	}
}
