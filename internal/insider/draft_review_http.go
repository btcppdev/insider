package insider

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

type draftThreadView struct {
	Root       *DraftComment
	Replies    []*DraftComment
	Outdated   bool
	CanResolve bool
}
type draftReviewPage struct {
	Review          *DraftReview
	Selected        *DraftSuggestion
	Version         *DraftVersion
	Diff            []DraftFieldDiff
	Threads         []draftThreadView
	ResolvedThreads []draftThreadView
	History         []*DraftVersion
	OpenSuggestions int
	CanApply        bool
	CanManage       bool
	OwnSuggestion   bool
}

func draftReviewView(p *Publication, user *User, review *DraftReview) *draftReviewPage {
	page := &draftReviewPage{Review: review, CanManage: user.CanSchedule(p), CanApply: user.CanSchedule(p) && reviewableDraft(p), History: append([]*DraftVersion{}, review.Versions...)}
	slices.Reverse(page.History)
	for _, suggestion := range review.Suggestions {
		if suggestion.State == "open" {
			page.OpenSuggestions++
		}
	}
	for _, c := range review.Comments {
		if c.ID != c.ThreadID {
			continue
		}
		thread := draftThreadView{Root: c, CanResolve: c.Author.ID == user.PersonID || page.CanManage}
		content := draftContent(p)
		if c.SuggestionID != "" {
			if suggestion := review.suggestion(c.SuggestionID); suggestion != nil {
				content = suggestion.Proposed
			}
		}
		thread.Outdated = c.Quote != "" && c.ContentHash != content.hash()
		for _, reply := range review.Comments {
			if reply.ID != c.ID && reply.ThreadID == c.ID {
				thread.Replies = append(thread.Replies, reply)
			}
		}
		if c.Resolved {
			page.ResolvedThreads = append(page.ResolvedThreads, thread)
		} else {
			page.Threads = append(page.Threads, thread)
		}
	}
	slices.Reverse(page.Threads)
	slices.Reverse(page.ResolvedThreads)
	return page
}

func (server *Server) draftReviewPage(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	p, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil || !user.CanViewPublication(p) {
		http.NotFound(w, r)
		return
	}
	review, err := server.store.DraftReview(r.Context(), p.ID, user)
	if err != nil {
		server.editorialSaveError(w, err)
		return
	}
	page := draftReviewView(p, user, review)
	if id := r.URL.Query().Get("suggestion"); id != "" {
		page.Selected = review.suggestion(id)
		if page.Selected == nil {
			http.NotFound(w, r)
			return
		}
	}
	if id := r.URL.Query().Get("version"); id != "" {
		for _, v := range review.Versions {
			if v.ID == id {
				page.Version = v
			}
		}
		if page.Version == nil {
			http.NotFound(w, r)
			return
		}
	}
	if page.Selected == nil && page.Version == nil && r.URL.Query().Get("comments") != "1" {
		for _, suggestion := range review.Suggestions {
			if suggestion.State == "open" {
				page.Selected = suggestion
				break
			}
		}
	}
	if page.Selected != nil {
		page.Diff = draftDiff(page.Selected.Base, page.Selected.Proposed)
		page.OwnSuggestion = page.Selected.Author.ID == user.PersonID
	} else if page.Version != nil {
		page.Diff = draftDiff(page.Version.Content, draftContent(p))
	}
	server.render(w, r, "draft_review.tmpl", pageData{Title: "Review · " + p.Title, User: user, Publication: p, DraftReviewPage: page, Notice: r.URL.Query().Get("notice")})
}

func reviewCommandFromForm(r *http.Request) DraftReviewCommand {
	version, _ := strconv.ParseInt(r.FormValue("review_version"), 10, 64)
	at, _ := time.Parse(time.RFC3339Nano, r.FormValue("version"))
	return DraftReviewCommand{Action: r.FormValue("action"), ID: r.FormValue("review_id"), Version: version, PublicationVersion: at,
		Content: DraftContent{r.FormValue("title"), r.FormValue("dek"), r.FormValue("markdown")}, Note: r.FormValue("review_note"), Body: r.FormValue("body"),
		ThreadID: r.FormValue("thread_id"), SuggestionID: r.FormValue("suggestion_id"), Field: r.FormValue("field"), Quote: r.FormValue("quote")}
}
func (server *Server) draftReviewAction(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	server.applyDraftReviewForm(w, r, user, reviewCommandFromForm(r))
}
func (server *Server) applyDraftReviewForm(w http.ResponseWriter, r *http.Request, user *User, cmd DraftReviewCommand) {
	p, review, err := server.store.UpdateDraftReview(r.Context(), r.PathValue("id"), user, cmd)
	if err != nil {
		switch {
		case errors.Is(err, ErrEditorialForbidden):
			http.Error(w, err.Error(), 403)
		case errors.Is(err, ErrNotFound):
			http.NotFound(w, r)
		case errors.Is(err, ErrDraftReviewConflict) && cmd.Action == "comment":
			http.Error(w, "That passage is not in the saved draft. Save your edits first, or remove the quote to leave a general comment.", 409)
		case errors.Is(err, ErrEditorialConflict), errors.Is(err, ErrDraftReviewConflict), errors.Is(err, ErrDraftReviewState):
			http.Error(w, err.Error(), 409)
		default:
			http.Error(w, err.Error(), 400)
		}
		return
	}
	message := map[string]string{"suggest": "Suggestion submitted for review.", "update_suggestion": "Suggestion updated.", "rebase_suggestion": "Suggestion now compares against the current draft.", "accept": "Suggestion applied. A new version was saved.", "reject": "Suggestion declined.", "withdraw": "Suggestion withdrawn.", "restore": "Earlier writing restored as a new version.", "comment": "Comment added.", "resolve": "Thread resolved.", "reopen": "Thread reopened."}[cmd.Action]
	if r.FormValue("review_workspace") == "editor" && cmd.Action == "rebase_suggestion" {
		message = "Suggestion updated."
	}
	server.wakeXArticleStaging()
	if p.NostrApprovalRequired && (cmd.Action == "accept" || cmd.Action == "restore") {
		http.Redirect(w, r, "/studio/articles/"+p.ID+"/edit?notice="+url.QueryEscape(message), http.StatusSeeOther)
		return
	}
	query := url.Values{"notice": {message}}
	if r.FormValue("comment_context") == "draft" {
		query.Set("comments", "1")
	}
	if cmd.Action == "suggest" {
		query.Set("suggestion", review.Suggestions[len(review.Suggestions)-1].ID)
	} else if strings.Contains(cmd.Action, "suggestion") || cmd.Action == "accept" || cmd.Action == "reject" || cmd.Action == "withdraw" {
		query.Set("suggestion", cmd.ID)
	} else if cmd.SuggestionID != "" {
		query.Set("suggestion", cmd.SuggestionID)
	}
	path := "/studio/articles/" + p.ID + "/reviews"
	if r.FormValue("review_workspace") == "editor" {
		path = "/studio/articles/" + p.ID + "/edit"
	}
	http.Redirect(w, r, path+"?"+query.Encode(), 303)
}
func (server *Server) draftChangesPreview(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	p, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil || !user.CanViewPublication(p) {
		http.NotFound(w, r)
		return
	}
	var input struct {
		Content DraftContent `json:"content"`
		Version time.Time    `json:"version"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || ensureJSONEnd(decoder) != nil {
		http.Error(w, "invalid changes preview", 400)
		return
	}
	if !input.Version.Equal(p.UpdatedAt) {
		http.Error(w, "The saved draft changed. Keep a copy of your writing before reloading.", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(draftDiff(draftContent(p), input.Content))
}
func (server *Server) apiDraftReview(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	if r.Method == http.MethodGet {
		review, err := server.store.DraftReview(r.Context(), p.ID, user)
		if err != nil {
			server.apiStoredError(w, err)
			return
		}
		apiJSON(w, 200, review)
		return
	}
	var cmd DraftReviewCommand
	if !apiDecode(w, r, &cmd) {
		return
	}
	p, review, err := server.store.UpdateDraftReview(r.Context(), p.ID, user, cmd)
	if err != nil {
		switch {
		case errors.Is(err, ErrDraftReviewConflict), errors.Is(err, ErrDraftReviewState):
			apiError(w, 409, "review_conflict", err.Error())
		case errors.Is(err, ErrEditorialForbidden), errors.Is(err, ErrEditorialConflict), errors.Is(err, ErrNotFound):
			server.apiStoredError(w, err)
		default:
			apiInvalid(w, err)
		}
		return
	}
	apiJSON(w, 200, map[string]any{"publication_version": p.UpdatedAt, "review": review})
}
