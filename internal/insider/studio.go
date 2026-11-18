package insider

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type studioFilter struct {
	Value, Label, URL string
	Count             int
	Active            bool
}
type studioRow struct {
	Publication                         *Publication
	PublishTime, EmailTime, Status, URL string
	NextAt                              time.Time
}
type studioPage struct {
	Filters                                 []studioFilter
	Rows                                    []studioRow
	Status, Query                           string
	Total, InProgress, Scheduled, Published int
}

func studioMatches(p *Publication, status string, upcoming bool) bool {
	switch status {
	case "all":
		return true
	case "in_progress":
		return p.Status == StatusDraft || p.Status == StatusReview || p.PendingRevision != nil
	case "in_review":
		return p.Status == StatusReview || p.PendingRevision != nil
	case "scheduled":
		return upcoming
	case "digests":
		return p.Kind == KindDigest
	default:
		return p.Kind != KindDigest && string(p.Status) == status
	}
}

func (server *Server) studio(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	status := r.URL.Query().Get("status")
	if status == "" {
		status = "all"
	}
	valid := map[string]string{"all": "All", "in_progress": "In progress", "draft": "Drafts", "in_review": "In review", "scheduled": "Upcoming", "published": "Published", "digests": "Digests"}
	if _, ok := valid[status]; !ok {
		http.Error(w, "Unknown publication view.", http.StatusBadRequest)
		return
	}
	items, err := server.store.List(r.Context(), true)
	if err != nil {
		server.internalError(w, err)
		return
	}
	view := &studioPage{Status: status, Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	counts := make(map[string]int)
	var visible []*Publication
	now := time.Now()
	for _, p := range items {
		if !user.CanViewPublication(p) {
			continue
		}
		view.Total++
		if studioMatches(p, "in_progress", false) {
			view.InProgress++
		}
		if p.Status == StatusPublished && p.Kind != KindDigest {
			view.Published++
		}
		row := studioRow{Publication: p, Status: strings.ReplaceAll(string(p.Status), "_", " "), URL: "/studio/articles/" + p.ID + "/edit"}
		upcoming := p.Status == StatusScheduled
		if upcoming && p.PublishAt != nil {
			row.NextAt = *p.PublishAt
			row.PublishTime = p.PublishAt.In(server.location).Format("Mon, Jan 2 · 3:04 PM MST")
		}
		if p.Kind == KindDigest {
			row.Status = "email digest"
		}
		if p.DeliversTo(DestinationEmail) && (p.Status == StatusScheduled || p.Status == StatusPublished) {
			at := p.EmailSendAt
			if at == nil {
				at = p.PublishAt
			}
			if at != nil && (at.After(now) || p.Status == StatusScheduled) {
				canceled := false
				deliveries, err := server.store.Deliveries(r.Context(), p.ID)
				if err != nil {
					server.internalError(w, err)
					return
				}
				for _, d := range deliveries {
					if d.Destination == DestinationEmail && (d.Status == DeliveryCanceled || d.Status == DeliveryAccepted || d.Status == DeliveryPublished) {
						canceled = true
					}
				}
				if !canceled {
					row.EmailTime = at.In(server.location).Format("Mon, Jan 2 · 3:04 PM MST")
					upcoming = true
					if row.NextAt.IsZero() || at.Before(row.NextAt) {
						row.NextAt = *at
					}
				}
			}
		}
		if upcoming {
			view.Scheduled++
		}
		if view.Query != "" && !strings.Contains(strings.ToLower(p.Title+" "+p.Dek+" "+strings.Join(p.Tags, " ")), strings.ToLower(view.Query)) {
			continue
		}
		for filter := range valid {
			if studioMatches(p, filter, upcoming) {
				counts[filter]++
			}
		}
		if studioMatches(p, status, upcoming) {
			view.Rows = append(view.Rows, row)
			visible = append(visible, p)
		}
	}
	sort.SliceStable(view.Rows, func(i, j int) bool {
		if status == "scheduled" && !view.Rows[i].NextAt.Equal(view.Rows[j].NextAt) {
			return view.Rows[i].NextAt.Before(view.Rows[j].NextAt)
		}
		if view.Rows[i].Publication.UpdatedAt.Equal(view.Rows[j].Publication.UpdatedAt) {
			return view.Rows[i].Publication.ID < view.Rows[j].Publication.ID
		}
		return view.Rows[i].Publication.UpdatedAt.After(view.Rows[j].Publication.UpdatedAt)
	})
	var schedules []digestScheduleView
	if user.CanReport() {
		all, err := server.digestScheduleViews(r.Context())
		if err != nil {
			server.internalError(w, err)
			return
		}
		for _, schedule := range all {
			if !schedule.Enabled {
				continue
			}
			view.Scheduled++
			if view.Query != "" && !strings.Contains(strings.ToLower(schedule.Name), strings.ToLower(view.Query)) {
				continue
			}
			counts["scheduled"]++
			if status == "all" || status == "scheduled" || status == "digests" {
				schedules = append(schedules, schedule)
			}
		}
		sort.Slice(schedules, func(i, j int) bool { return schedules[i].NextSendAt.Before(schedules[j].NextSendAt) })
	}
	for _, value := range []string{"all", "in_progress", "draft", "in_review", "scheduled", "published", "digests"} {
		q := url.Values{"status": {value}}
		if view.Query != "" {
			q.Set("q", view.Query)
		}
		view.Filters = append(view.Filters, studioFilter{value, valid[value], "/studio?" + q.Encode(), counts[value], value == status})
	}
	server.render(w, r, "studio.tmpl", pageData{Title: "Studio", Publications: visible, Studio: view, DigestSchedules: schedules, User: user, Notice: r.URL.Query().Get("notice")})
}

type digestScheduleView struct {
	WeeklyDigestSchedule
	Name, Clock, NextLocal string
	Days                   []digestWeekday
}
type digestWeekday struct {
	Value    int
	Name     string
	Selected bool
}

func (server *Server) digestScheduleViews(ctx context.Context) ([]digestScheduleView, error) {
	stored, err := server.store.WeeklyDigestSchedules(ctx)
	if err != nil {
		return nil, err
	}
	byStream := make(map[string]WeeklyDigestSchedule)
	for _, s := range stored {
		byStream[s.Stream] = s
	}
	var views []digestScheduleView
	for _, stream := range NewsletterStreams() {
		if !stream.AllowDigest {
			continue
		}
		s, ok := byStream[stream.ID]
		if !ok {
			s = WeeklyDigestSchedule{Stream: stream.ID, Weekday: time.Friday, Hour: 9, Timezone: server.config.EditorialTimezone}
		}
		view := digestScheduleView{WeeklyDigestSchedule: s, Name: stream.Name, Clock: fmt.Sprintf("%02d:%02d", s.Hour, s.Minute)}
		if s.Enabled {
			loc, _ := time.LoadLocation(s.Timezone)
			view.NextLocal = s.NextSendAt.In(loc).Format("Mon, Jan 2 · 3:04 PM MST")
		}
		for day := 0; day < 7; day++ {
			view.Days = append(view.Days, digestWeekday{day, time.Weekday(day).String(), s.Weekday == time.Weekday(day)})
		}
		views = append(views, view)
	}
	return views, nil
}
