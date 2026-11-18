package insider

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func (server *Server) digestSettings(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	views, err := server.digestScheduleViews(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	server.render(w, r, "digests.tmpl", pageData{Title: "Weekly digests", User: user, DigestSchedules: views, Notice: r.URL.Query().Get("notice")})
}

func (server *Server) saveDigestSettings(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if !server.validCSRF(r) {
		http.Error(w, "Invalid CSRF token.", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid digest schedule.", http.StatusBadRequest)
		return
	}
	day, dayErr := strconv.Atoi(r.PostForm.Get("weekday"))
	clock, clockErr := time.Parse("15:04", r.PostForm.Get("time"))
	version, versionErr := strconv.ParseInt(r.PostForm.Get("version"), 10, 64)
	if dayErr != nil || clockErr != nil || versionErr != nil || version < 0 {
		http.Error(w, "Choose a valid weekly day and time.", http.StatusBadRequest)
		return
	}
	schedule := &WeeklyDigestSchedule{Stream: r.PostForm.Get("stream"), Enabled: r.PostForm.Get("enabled") == "1", Weekday: time.Weekday(day), Hour: clock.Hour(), Minute: clock.Minute(), Timezone: server.config.EditorialTimezone, UpdatedBy: user.PersonID}
	if err := schedule.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := server.store.SaveWeeklyDigestSchedule(r.Context(), schedule, version, time.Now().UTC()); err != nil {
		if errors.Is(err, ErrEditorialConflict) {
			http.Error(w, "This schedule changed. Reload it before saving.", http.StatusConflict)
			return
		}
		server.internalError(w, err)
		return
	}
	notice := "Weekly schedule saved."
	if !schedule.Enabled {
		notice = "Weekly schedule paused. Previously queued emails can be canceled from their digest details."
	}
	http.Redirect(w, r, "/studio/digests?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

func (server *Server) renderDigest(w http.ResponseWriter, r *http.Request, p *Publication, user *User) {
	if !user.CanViewPublication(p) {
		http.NotFound(w, r)
		return
	}
	deliveries, err := server.store.Deliveries(r.Context(), p.ID)
	if err != nil {
		server.internalError(w, err)
		return
	}
	stats, err := server.store.Stats(r.Context(), p.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		server.internalError(w, err)
		return
	}
	server.render(w, r, "digest.tmpl", pageData{Title: p.Title, User: user, Publication: p, Deliveries: deliveries, Stats: stats, Notice: r.URL.Query().Get("notice")})
}

func (server *Server) cancelDigest(w http.ResponseWriter, r *http.Request) {
	if server.requireEditor(w, r) == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "Invalid CSRF token.", http.StatusBadRequest)
		return
	}
	p, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil || p.Kind != KindDigest {
		http.NotFound(w, r)
		return
	}
	if err := server.store.CancelDelivery(r.Context(), p.ID, DestinationEmail); err != nil {
		server.internalError(w, err)
		return
	}
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}
	http.Redirect(w, r, "/studio/articles/"+p.ID+"/edit?notice="+url.QueryEscape("Digest canceled. Emails already sent cannot be recalled."), http.StatusSeeOther)
}
