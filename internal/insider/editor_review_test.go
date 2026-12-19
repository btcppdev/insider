package insider

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestEditorReviewWorkingCopies(t *testing.T) {
	p := defaultPublicationTemplate().Content.Draft(editorialUser("owner", "insider-reporter"))
	p.Markdown = "Opening\n\nClosing"
	base := draftContent(p)
	proposed := base
	proposed.Markdown = "Better opening\n\nClosing"
	suggestion := &DraftSuggestion{ID: "suggestion", Author: ReviewActor{ID: "contributor", Name: "Contributor"}, State: "open", Base: base, Proposed: proposed, Version: 1}
	review := &DraftReview{Suggestions: []*DraftSuggestion{suggestion}}
	p.Markdown = "Opening\n\nNew closing"
	user := editorialUser("contributor", "insider-contributor")
	view := editorReviewView(p, user, review)
	if view.CanApply || !view.CanSuggest || !view.Suggestions[0].Own || view.Suggestions[0].Conflict || view.Suggestions[0].Working.Markdown != "Better opening\n\nNew closing" {
		t.Fatal("working copy lost unrelated edits", view)
	}
	if !view.HasSuggestion("suggestion") || view.HasSuggestion("missing") {
		t.Fatal("incorrect suggestion anchor")
	}
	p.Markdown = "Different opening\n\nNew closing"
	view = editorReviewView(p, user, review)
	if !view.Suggestions[0].Conflict || view.Suggestions[0].Working.Markdown != p.Markdown {
		t.Fatal("overlapping proposal replaced current writing")
	}
	if suggestion.Base != base || suggestion.Proposed != proposed {
		t.Fatal("view mutated proposal")
	}
	suggestion.State = "accepted"
	if got := editorReviewView(p, user, review); len(got.Suggestions) != 0 {
		t.Fatal("accepted suggestion remains active")
	}
	p.PendingRevision = &Publication{Markdown: "Legacy proposed writing"}
	if editorReviewView(p, user, review) != nil {
		t.Fatal("legacy revision uses the canonical draft as its working copy")
	}
}

func workspaceState(t *testing.T, body string) *editorReview {
	t.Helper()
	start := strings.Index(body, `data-review-state>`)
	if start < 0 {
		t.Fatal("missing review state")
	}
	body = body[start+len(`data-review-state>`):]
	end := strings.Index(body, "</script>")
	if end < 0 {
		t.Fatal("missing review state terminator")
	}
	var view editorReview
	if err := json.Unmarshal([]byte(body[:end]), &view); err != nil {
		t.Fatalf("invalid review state: %v: %.150s", err, body)
	}
	return &view
}

func TestEditorReviewWorkspaceHTTP(t *testing.T) {
	server, store, p, other := editorialFixture(t)
	ctx := context.Background()
	owner := editorialUser("reporter", "insider-reporter")
	contributor := editorialUser("contributor", "insider-contributor")
	endpoint := "/studio/articles/" + p.ID + "/reviews"
	proposed := draftContent(p)
	proposed.Markdown += "\n\nContributor addition."
	create := url.Values{"action": {"suggest"}, "review_workspace": {"editor"}, "version": {p.UpdatedAt.Format(time.RFC3339Nano)}, "title": {proposed.Title}, "dek": {proposed.Subtitle}, "markdown": {proposed.Markdown}, "review_note": {"</script><script>alert('unsafe')</script>"}}
	response := editorialRequest(t, server, contributor, "POST", endpoint, create)
	if response.Code != 303 || !strings.Contains(response.Header().Get("Location"), "/edit?") {
		t.Fatal("suggestion left workspace", response.Code, response.Body.String())
	}
	page := editorialRequest(t, server, contributor, "GET", response.Header().Get("Location"), nil)
	if page.Code != 200 {
		t.Fatal(page.Code, page.Body.String())
	}
	state := workspaceState(t, page.Body.String())
	if len(state.Suggestions) != 1 || state.Content.Markdown != p.Markdown || state.CanApply {
		t.Fatal("suggestion changed approved draft or permissions")
	}
	if strings.Contains(page.Body.String(), "</script><script>alert('unsafe')</script>") || strings.Contains(page.Body.String(), `aria-label="Studio navigation"`) {
		t.Fatal("unsafe script or full studio shown to contributor")
	}
	for _, label := range []string{"Edit in document", "Show passage", "Suggest change", "Review article"} {
		if !strings.Contains(page.Body.String(), label) {
			t.Fatal("missing review control", label)
		}
	}
	id := state.Suggestions[0].Suggestion.ID
	if _, _, err := store.UpdateDraftReview(ctx, p.ID, contributor, DraftReviewCommand{Action: "comment", SuggestionID: id, Body: "Discussion attached to this proposal."}); err != nil {
		t.Fatal(err)
	}
	// Updating the existing proposal preserves its identity and leaves the draft unchanged.
	create.Set("action", "rebase_suggestion")
	create.Set("review_id", id)
	create.Set("review_version", "1")
	create.Set("markdown", proposed.Markdown+" More detail.")
	response = editorialRequest(t, server, contributor, "POST", endpoint, create)
	if response.Code != 303 {
		t.Fatal(response.Code, response.Body.String())
	}
	review, _ := store.DraftReview(ctx, p.ID, owner)
	if len(review.Suggestions) != 1 || review.Suggestions[0].Version != 2 {
		t.Fatal("update created duplicate suggestion")
	}
	saved, _ := store.GetByID(ctx, p.ID)
	if saved.Markdown != p.Markdown {
		t.Fatal("update published proposal")
	}
	if r := editorialRequest(t, server, owner, "POST", endpoint, create); r.Code != 403 {
		t.Fatal("another user updated proposal", r.Code)
	}
	if r := editorialRequest(t, server, contributor, "POST", endpoint, url.Values{"action": {"accept"}, "review_workspace": {"editor"}, "review_id": {id}, "review_version": {"2"}, "version": {p.UpdatedAt.Format(time.RFC3339Nano)}}); r.Code != 403 {
		t.Fatal("contributor accepted proposal", r.Code)
	}
	// A stale comparison cannot discard writing saved after the editor loaded.
	saved.Markdown = "A newer editor paragraph.\n\n" + saved.Markdown
	if err := store.SaveEditorial(ctx, saved, owner, saved.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	create.Set("review_version", "2")
	if r := editorialRequest(t, server, contributor, "POST", endpoint, create); r.Code != 409 {
		t.Fatal("stale update accepted", r.Code)
	}
	view := editorReviewView(saved, contributor, review)
	if !strings.Contains(view.Suggestions[0].Working.Markdown, "A newer editor paragraph.") {
		t.Fatal("working copy dropped latest paragraph")
	}
	// Accepting still saves the merged draft through the existing guarded workflow.
	response = editorialRequest(t, server, owner, "POST", endpoint, url.Values{"action": {"accept"}, "review_workspace": {"editor"}, "review_id": {id}, "review_version": {"2"}, "version": {saved.UpdatedAt.Format(time.RFC3339Nano)}})
	if response.Code != 303 || !strings.Contains(response.Header().Get("Location"), "/edit?") {
		t.Fatal("accept left workspace", response.Code, response.Body.String())
	}
	saved, _ = store.GetByID(ctx, p.ID)
	if !strings.Contains(saved.Markdown, "Contributor addition. More detail.") || !strings.Contains(saved.Markdown, "A newer editor paragraph.") {
		t.Fatal("accept lost writing", saved.Markdown)
	}
	page = editorialRequest(t, server, owner, "GET", response.Header().Get("Location"), nil)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `href="`+endpoint+`?suggestion=`+id+`"`) {
		t.Fatal("closed suggestion discussion has no history link", page.Code)
	}
	if r := editorialRequest(t, server, contributor, "GET", "/studio/articles/"+other.ID+"/edit", nil); r.Code != 404 {
		t.Fatal("unassigned review leaked", r.Code)
	}
}
