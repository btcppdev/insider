package insider

import (
	"errors"
	"net/http"
	"net/url"
	"time"
)

func (server *Server) deleteDraft(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	p, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !user.CanEditPublication(p) {
		http.Error(w, "Only an author or editor can delete this draft.", http.StatusForbidden)
		return
	}
	if !deletableDraft(p) {
		http.Error(w, ErrDraftDeleteState.Error(), http.StatusConflict)
		return
	}
	if r.Method == http.MethodGet {
		hasXCopy := false
		if store, ok := server.store.(XArticleStageStore); ok {
			stage, err := store.XArticleStage(r.Context(), p.ID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				server.internalError(w, err)
				return
			}
			hasXCopy = stage != nil
		}
		server.render(w, r, "draft_delete.tmpl", pageData{Title: "Delete draft · " + p.Title, Publication: p, User: user, DeleteDraftHasXCopy: hasXCopy})
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	expected, err := time.Parse(time.RFC3339Nano, r.FormValue("version"))
	if err != nil {
		server.editorialSaveError(w, ErrEditorialConflict)
		return
	}
	if err = server.store.DeleteDraft(r.Context(), p.ID, user, expected); err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			http.NotFound(w, r)
		case errors.Is(err, ErrDraftDeleteState), errors.Is(err, ErrDraftDeleteHistory), errors.Is(err, ErrDraftDeleteStaging):
			http.Error(w, err.Error(), http.StatusConflict)
		default:
			server.editorialSaveError(w, err)
		}
		return
	}
	http.Redirect(w, r, "/studio?notice="+url.QueryEscape("Draft deleted."), http.StatusSeeOther)
}
