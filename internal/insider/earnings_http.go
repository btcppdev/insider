package insider

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

func (server *Server) earningsSettings(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	preference, err := server.store.AuthorEarningsPreference(r.Context(), user.PersonID)
	if errors.Is(err, ErrNotFound) {
		preference = DefaultAuthorEarningsPreference(user.PersonID)
	} else if err != nil {
		server.internalError(w, err)
		return
	}
	server.render(w, r, "earnings.tmpl", pageData{
		Title: "Earnings & giving · Insider", User: user, Notice: r.URL.Query().Get("notice"),
		EarningsPreference: preference, ApprovedCharities: ApprovedCharities(),
	})
}

func (server *Server) updateEarningsSettings(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid earnings preference", http.StatusBadRequest)
		return
	}
	selection := strings.TrimSpace(r.FormValue("destination"))
	preference := &AuthorEarningsPreference{PersonID: user.PersonID, Destination: EarningsDestination(selection)}
	if strings.HasPrefix(selection, "charity:") {
		preference.Destination = EarningsToCharity
		preference.CharityID = strings.TrimPrefix(selection, "charity:")
		preference.AllocationBPS = 10_000
	}
	if err := preference.Validate(); err != nil {
		server.render(w, r, "earnings.tmpl", pageData{
			Title: "Earnings & giving · Insider", User: user, FormError: err.Error(),
			EarningsPreference: preference, ApprovedCharities: ApprovedCharities(),
		})
		return
	}
	if err := server.store.SaveAuthorEarningsPreference(r.Context(), preference); err != nil {
		server.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/earnings?notice="+url.QueryEscape("Your preference was saved for future earnings."), http.StatusSeeOther)
}
