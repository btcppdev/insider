package insider

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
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
	data := pageData{
		Title: "Earnings · Insider", User: user, Notice: r.URL.Query().Get("notice"),
		EarningsPreference: preference,
	}
	if server.tipsEnabled() {
		endpoint, err := url.Parse(server.config.TipEndpoint)
		if err == nil {
			endpoint.Path = path.Join(path.Dir(endpoint.Path), "tip-earnings", user.PersonID)
			endpoint.RawPath = ""
			endpoint.RawQuery = ""
			endpoint.Fragment = ""
			data.TipEarnings = new(tipEarnings)
			err = server.tipAPI(r, http.MethodGet, endpoint.String(), nil, data.TipEarnings)
		}
		if err != nil {
			data.TipEarnings = nil
			data.TipEarningsError = "Tip earnings are temporarily unavailable. Please try again later."
		}
	}
	server.render(w, r, "earnings.tmpl", data)
}

type tipEarnings struct {
	AccruedSats  int64 `json:"accrued_sats"`
	ReversedSats int64 `json:"reversed_sats"`
	BalanceSats  int64 `json:"balance_sats"`
	Entries      []struct {
		ArticleTitle string    `json:"article_title"`
		ArticleURL   string    `json:"article_url"`
		Kind         string    `json:"kind"`
		AmountSats   int64     `json:"amount_sats"`
		RecordedAt   time.Time `json:"recorded_at"`
	} `json:"entries"`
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
			Title: "Earnings · Insider", User: user, FormError: err.Error(),
			EarningsPreference: preference,
		})
		return
	}
	if err := server.store.SaveAuthorEarningsPreference(r.Context(), preference); err != nil {
		server.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/earnings?notice="+url.QueryEscape("Your preference was saved for future earnings."), http.StatusSeeOther)
}
