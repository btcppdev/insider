package insider

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type calendarDestination struct {
	Value    Destination `json:"value"`
	Label    string      `json:"label"`
	Selected bool        `json:"selected"`
	Locked   bool        `json:"locked"`
	Note     string      `json:"note"`
}

type calendarDeliveryView struct {
	Label, Status, Time, Note string
}

func calendarEditReason(p *Publication, user *User) string {
	switch {
	case p.Kind == KindDigest:
		return "This digest has already been generated. Open its details to manage delivery."
	case p.Status == StatusPublished:
		return "This story is already published. Open the editor to manage its deliveries."
	case !user.CanSchedule(p):
		return "Only the owning reporter or an editor can change this schedule."
	case p.PendingRevision != nil:
		return "Review the pending changes in the editor before changing this schedule."
	case p.Status != StatusScheduled:
		return "This story is no longer scheduled. Open the editor to schedule it."
	}
	return ""
}

func (server *Server) calendarLocalTime(at *time.Time) string {
	if at == nil {
		return ""
	}
	return at.In(server.location).Format("2006-01-02T15:04")
}

func (server *Server) calendarPublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	deliveries, err := server.store.Deliveries(r.Context(), p.ID)
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	signing, err := server.store.NostrSigning(r.Context(), p.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		server.apiStoredError(w, err)
		return
	}
	var destinations []calendarDestination
	if p.Kind != KindDigest {
		destinations = append(destinations, calendarDestination{DestinationWeb, "Website", true, true, "Every story has a website version."})
	}
	for _, d := range []Destination{DestinationEmail, DestinationNostr, DestinationX, DestinationYouTube} {
		if p.Kind == KindDigest && d != DestinationEmail {
			continue
		}
		if d == DestinationYouTube && !p.DeliversTo(d) && (p.Kind != KindVideo || p.Media == nil || p.Access != AccessPublic) {
			continue
		}
		note := ""
		if d == DestinationX && p.XFormat == "article" {
			note = "Native Article with the public story or paywall preview and full-article link."
		}
		if d == DestinationYouTube {
			note = "Upload starts after website publication; public after processing."
		}
		destinations = append(destinations, calendarDestination{d, calendarChannelLabel(string(d)), p.DeliversTo(d), false, note})
	}
	eligibilityAt := time.Now()
	if p.PublishAt != nil {
		eligibilityAt = *p.PublishAt
	}
	if p.Kind == KindPodcast {
		destinations = append(destinations, calendarDestination{DestinationPodcast, "Podcast RSS", p.EffectiveAccess(eligibilityAt) == AccessPublic, true, "Included automatically when the episode is public. Podcast apps update from this feed."})
	}
	status := []calendarDeliveryView{}
	for _, event := range publicationCalendarEvents(p, deliveries, time.Now()) {
		status = append(status, calendarDeliveryView{event.Label, event.Status, event.At.In(server.location).Format("Mon, Jan 2 · 3:04 PM MST"), event.TimingNote})
	}
	for _, delivery := range deliveries {
		if delivery.Status == DeliveryCanceled && p.DeliversTo(delivery.Destination) {
			status = append(status, calendarDeliveryView{calendarChannelLabel(string(delivery.Destination)), "Canceled", "", ""})
		}
	}
	apiJSON(w, 200, map[string]any{
		"mode": "publication", "title": p.Title, "kind": p.Kind, "status": p.Status,
		"version": p.UpdatedAt.Format(time.RFC3339Nano), "timezone": server.config.EditorialTimezone,
		"publish_at": server.calendarLocalTime(p.PublishAt), "email_send_at": server.calendarLocalTime(p.EmailSendAt),
		"can_edit": calendarEditReason(p, user) == "", "reason": calendarEditReason(p, user),
		"destinations": destinations, "deliveries": status, "nostr_approved": nostrSigningMatches(p, server.config.BaseURL, signing) == nil,
		"editor_url": "/studio/articles/" + url.PathEscape(p.ID) + "/edit",
	})
}

// Preserve the exact stored instant when a minute-resolution field is unchanged,
// including seconds and the second occurrence of an autumn daylight-saving hour.
func (server *Server) calendarFormTime(value string, previous *time.Time) (*time.Time, error) {
	if value == "" {
		return nil, nil
	}
	if previous != nil && value == server.calendarLocalTime(previous) {
		return previous, nil
	}
	at, err := server.parseEditorialTime(value)
	return &at, err
}

func calendarReturnURL(value, notice string) string {
	u, err := url.Parse(value)
	if err != nil || u.IsAbs() || u.Host != "" || u.Path != "/studio/calendar" {
		u = &url.URL{Path: "/studio/calendar"}
	}
	u.Fragment = ""
	q := u.Query()
	q.Set("notice", notice)
	u.RawQuery = q.Encode()
	return u.String()
}

func (server *Server) saveCalendarPublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !server.validCSRF(r) {
		apiError(w, 400, "invalid_form", "Unable to verify this form. Reload the calendar and try again.")
		return
	}
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	if !user.CanSchedule(p) {
		apiError(w, 403, "forbidden", "Only the owning reporter or an editor can change this schedule.")
		return
	}
	if reason := calendarEditReason(p, user); reason != "" {
		apiError(w, 409, "schedule_unavailable", reason)
		return
	}
	expected, err := time.Parse(time.RFC3339Nano, r.PostForm.Get("version"))
	if err != nil || !expected.Equal(p.UpdatedAt) {
		apiError(w, 409, "version_conflict", "This story changed. Reload its details before saving.")
		return
	}
	message := "Schedule updated."
	needsApproval := false
	switch r.PostForm.Get("action") {
	case "unschedule":
		p.Status = StatusDraft
		message = "Story returned to draft. Its publication schedule has been removed."
	case "reschedule", "prepare_nostr":
		p.PublishAt, err = server.calendarFormTime(r.PostForm.Get("publish_at"), p.PublishAt)
		if err != nil || p.PublishAt == nil || !p.PublishAt.After(time.Now()) {
			apiError(w, 400, "invalid_time", "Choose a valid future website time in "+server.config.EditorialTimezone+".")
			return
		}
		p.Destinations = []Destination{DestinationWeb}
		seen := map[Destination]bool{DestinationWeb: true}
		for _, value := range r.PostForm["destinations"] {
			d := Destination(value)
			if d != DestinationWeb && d != DestinationEmail && d != DestinationNostr && d != DestinationX && d != DestinationYouTube {
				apiError(w, 400, "invalid_destination", "Choose a supported publication destination.")
				return
			}
			if !seen[d] {
				p.Destinations = append(p.Destinations, d)
				seen[d] = true
			}
		}
		if p.DeliversTo(DestinationEmail) {
			p.EmailSendAt, err = server.calendarFormTime(r.PostForm.Get("email_send_at"), p.EmailSendAt)
			if err != nil {
				apiError(w, 400, "invalid_time", "Choose a valid email time in "+server.config.EditorialTimezone+".")
				return
			}
		} else {
			p.EmailSendAt = nil
		}
		issues, err := server.apiScheduleIssues(r.Context(), p, user)
		if err != nil {
			server.apiStoredError(w, err)
			return
		}
		for _, issue := range issues {
			if issue.Code == "nostr_approval_required" {
				needsApproval = true
				continue
			}
			apiError(w, 400, issue.Code, issue.Message)
			return
		}
		if needsApproval {
			if r.PostForm.Get("action") != "prepare_nostr" {
				apiError(w, 409, "nostr_approval_required", "This change needs a new Bunker approval. Save for Nostr approval to remove the current schedule and review the updated event.")
				return
			}
			p.Status = StatusReview
			message = "Timing saved for Nostr approval. Approve the updated event, then schedule the story again."
		}
	default:
		apiError(w, 400, "invalid_action", "Choose a schedule action.")
		return
	}
	if err := server.store.SaveEditorial(r.Context(), p, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	redirect := calendarReturnURL(r.PostForm.Get("return_to"), message)
	if needsApproval {
		redirect = "/studio/articles/" + url.PathEscape(p.ID) + "/edit?notice=" + url.QueryEscape(message)
	}
	apiJSON(w, 200, map[string]string{"redirect": redirect})
}

func (server *Server) calendarDigest(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	schedules, err := server.digestScheduleViews(r.Context())
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	for _, s := range schedules {
		if s.Stream != r.PathValue("stream") {
			continue
		}
		reason := ""
		if !user.CanEdit() {
			reason = "Only editors can change a weekly digest schedule."
		}
		apiJSON(w, 200, map[string]any{"mode": "digest", "title": s.Name + " · weekly digest", "kind": "Recurring email", "status": "Weekly schedule", "version": strconv.FormatInt(s.Version, 10), "can_edit": user.CanEdit(), "reason": reason, "timezone": s.Timezone, "weekday": int(s.Weekday), "time": fmt.Sprintf("%02d:%02d", s.Hour, s.Minute), "enabled": s.Enabled, "editor_url": "/studio/digests"})
		return
	}
	apiError(w, 404, "not_found", "Weekly schedule not found.")
}

func (server *Server) saveCalendarDigest(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil || !server.validCSRF(r) {
		apiError(w, 400, "invalid_form", "Unable to verify this form. Reload the calendar and try again.")
		return
	}
	day, dayErr := strconv.Atoi(r.PostForm.Get("weekday"))
	clock, clockErr := time.Parse("15:04", r.PostForm.Get("time"))
	version, versionErr := strconv.ParseInt(r.PostForm.Get("version"), 10, 64)
	if dayErr != nil || clockErr != nil || versionErr != nil || version < 0 {
		apiError(w, 400, "invalid_time", "Choose a valid weekly day and time.")
		return
	}
	s := &WeeklyDigestSchedule{Stream: r.PathValue("stream"), Enabled: r.PostForm.Get("enabled") == "1", Weekday: time.Weekday(day), Hour: clock.Hour(), Minute: clock.Minute(), Timezone: server.config.EditorialTimezone, UpdatedBy: user.PersonID}
	if err := s.Validate(); err != nil {
		apiError(w, 400, "invalid_schedule", err.Error())
		return
	}
	if err := server.store.SaveWeeklyDigestSchedule(r.Context(), s, version, time.Now().UTC()); err != nil {
		server.apiStoredError(w, err)
		return
	}
	message := "Weekly schedule updated for all future rounds."
	if !s.Enabled {
		message = "Weekly schedule paused. Previously queued emails are unchanged."
	}
	apiJSON(w, 200, map[string]string{"redirect": calendarReturnURL(r.PostForm.Get("return_to"), message)})
}
