package insider

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func calendarScheduledFixture(t *testing.T) (*Server, *MemoryStore, *Publication) {
	t.Helper()
	server, store, p, _ := editorialFixture(t)
	at := time.Now().Add(48 * time.Hour).Truncate(time.Minute)
	email := at.Add(time.Hour)
	p.Status, p.PublishAt, p.EmailSendAt = StatusScheduled, &at, &email
	p.Destinations = []Destination{DestinationWeb, DestinationEmail, DestinationX}
	p.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return server, store, p
}

func calendarScheduleForm(server *Server, p *Publication) url.Values {
	return url.Values{"version": {p.UpdatedAt.Format(time.RFC3339Nano)}, "action": {"reschedule"}, "publish_at": {server.calendarLocalTime(p.PublishAt)}, "email_send_at": {server.calendarLocalTime(p.EmailSendAt)}, "destinations": {"email", "x"}, "return_to": {"/studio/calendar?view=week&channel=email&q=signal"}}
}

func TestCalendarEditPermissionsAndPrivateDetails(t *testing.T) {
	server, _, p := calendarScheduledFixture(t)
	path := "/studio/calendar/publications/" + p.ID
	for _, tc := range []struct {
		id, role string
		status   int
		canEdit  bool
	}{
		{"reporter", "insider-reporter", 200, true},
		{"other", "insider-reporter", 200, false},
		{"editor", "insider-editor", 200, true},
		{"contributor", "insider-contributor", 200, false},
		{"unassigned", "insider-contributor", 404, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			user := editorialUser(tc.id, tc.role)
			response := editorialRequest(t, server, user, "GET", path, nil)
			if response.Code != tc.status {
				t.Fatalf("details: %d %s", response.Code, response.Body.String())
			}
			if response.Code == 200 {
				var result struct {
					Data struct {
						CanEdit bool `json:"can_edit"`
					}
				}
				if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Data.CanEdit != tc.canEdit {
					t.Fatalf("incorrect edit capability: %s", response.Body.String())
				}
				if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
					t.Fatal("private schedule can be cached")
				}
			}
			if !tc.canEdit {
				response = editorialRequest(t, server, user, "POST", path, calendarScheduleForm(server, p))
				if response.Code != 403 && response.Code != 404 {
					t.Fatalf("unauthorized schedule change: %d %s", response.Code, response.Body.String())
				}
			}
		})
	}
}

func TestCalendarReschedulePreservesContentAndFilters(t *testing.T) {
	server, store, p := calendarScheduledFixture(t)
	form := calendarScheduleForm(server, p)
	next := p.PublishAt.Add(24 * time.Hour)
	form.Set("publish_at", server.calendarLocalTime(&next))
	form.Set("email_send_at", "")
	form.Set("title", "must not overwrite story")
	form.Set("markdown", "must not overwrite body")
	form["destinations"] = []string{"email"}
	response := editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/calendar/publications/"+p.ID, form)
	if response.Code != 200 {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	saved, _ := store.GetByID(context.Background(), p.ID)
	if saved.Status != StatusScheduled || !saved.PublishAt.Equal(next) || saved.EmailSendAt != nil || saved.DeliversTo(DestinationX) || !saved.DeliversTo(DestinationEmail) || saved.Title != p.Title || saved.Markdown != p.Markdown {
		t.Fatalf("unexpected reschedule: %+v", saved)
	}
	var result struct{ Data map[string]string }
	_ = json.Unmarshal(response.Body.Bytes(), &result)
	u, _ := url.Parse(result.Data["redirect"])
	if u.Path != "/studio/calendar" || u.Query().Get("view") != "week" || u.Query().Get("channel") != "email" || u.Query().Get("q") != "signal" {
		t.Fatalf("calendar filters lost: %s", result.Data["redirect"])
	}
	// The old modal cannot overwrite a later edit.
	response = editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/calendar/publications/"+p.ID, form)
	if response.Code != 409 {
		t.Fatalf("stale save accepted: %d", response.Code)
	}
}

func TestCalendarRejectsInvalidSchedulesWithoutMutation(t *testing.T) {
	for _, failure := range []string{"missing version", "past", "before web", "invalid destination", "missing time", "pending revision", "published"} {
		t.Run(failure, func(t *testing.T) {
			server, store, p := calendarScheduledFixture(t)
			switch failure {
			case "pending revision":
				p.PendingRevision = clonePublication(p)
			case "published":
				p.Status = StatusPublished
				at := time.Now().Add(-time.Hour)
				p.PublishedAt = &at
			}
			if err := store.Save(context.Background(), p); err != nil {
				t.Fatal(err)
			}
			form := calendarScheduleForm(server, p)
			switch failure {
			case "missing version":
				form.Del("version")
			case "past":
				form.Set("publish_at", "2020-01-01T12:00")
			case "before web":
				early := p.PublishAt.Add(-time.Hour)
				form.Set("email_send_at", server.calendarLocalTime(&early))
			case "invalid destination":
				form["destinations"] = []string{"unknown"}
			case "missing time":
				form.Del("publish_at")
			}
			response := editorialRequest(t, server, editorialUser("editor", "insider-editor"), "POST", "/studio/calendar/publications/"+p.ID, form)
			if response.Code != 400 && response.Code != 409 {
				t.Fatalf("invalid save: %d %s", response.Code, response.Body.String())
			}
			saved, _ := store.GetByID(context.Background(), p.ID)
			if !saved.UpdatedAt.Equal(p.UpdatedAt) || !equalOptionalTime(saved.PublishAt, p.PublishAt) || saved.Status != p.Status {
				t.Fatal("invalid change mutated schedule")
			}
		})
	}
}

func TestCalendarNostrRescheduleNeedsExplicitReapproval(t *testing.T) {
	server, store, p := calendarScheduledFixture(t)
	p.Destinations = append(p.Destinations, DestinationNostr)
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	event := publicationNostrEvent(p, server.config.BaseURL, time.Now())
	signed := toNostrEvent(event)
	if err := signed.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	signing := &NostrSigning{PublicationID: p.ID, RequestID: "calendar-approval", State: NostrSigningSigned, SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, SignedEvent: fromNostrEvent(signed), EventID: signed.ID.Hex(), SignerPubKey: signed.PubKey.Hex()}
	if err := store.BeginNostrSigning(context.Background(), signing); err != nil {
		t.Fatal(err)
	}
	form := calendarScheduleForm(server, p)
	form["destinations"] = []string{"email", "nostr"}
	// Email-only timing changes retain the exact Nostr authorization.
	email := p.EmailSendAt.Add(time.Hour)
	form.Set("email_send_at", server.calendarLocalTime(&email))
	user := editorialUser("reporter", "insider-reporter")
	path := "/studio/calendar/publications/" + p.ID
	response := editorialRequest(t, server, user, "POST", path, form)
	if response.Code != 200 {
		t.Fatalf("valid signature rejected for email change: %d %s", response.Code, response.Body.String())
	}
	p, _ = store.GetByID(context.Background(), p.ID)
	form.Set("version", p.UpdatedAt.Format(time.RFC3339Nano))
	next := p.PublishAt.Add(24 * time.Hour)
	form.Set("publish_at", server.calendarLocalTime(&next))
	form.Set("email_send_at", "")
	response = editorialRequest(t, server, user, "POST", path, form)
	if response.Code != 409 || !strings.Contains(response.Body.String(), "nostr_approval_required") {
		t.Fatalf("stale signature allowed: %d %s", response.Code, response.Body.String())
	}
	unchanged, _ := store.GetByID(context.Background(), p.ID)
	if !unchanged.PublishAt.Equal(*p.PublishAt) || unchanged.Status != StatusScheduled {
		t.Fatal("rejected signature change removed the existing schedule")
	}
	form.Set("action", "prepare_nostr")
	response = editorialRequest(t, server, user, "POST", path, form)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "/edit?") {
		t.Fatalf("could not prepare approval: %d %s", response.Code, response.Body.String())
	}
	p, _ = store.GetByID(context.Background(), p.ID)
	if p.Status != StatusReview || !p.PublishAt.Equal(next) || len(publicationCalendarEvents(p, nil, time.Now())) != 0 {
		t.Fatal("unsigned reschedule left a live calendar entry")
	}
}

func TestCalendarUnscheduleAndCSRF(t *testing.T) {
	server, store, p := calendarScheduledFixture(t)
	user := editorialUser("reporter", "insider-reporter")
	path := "/studio/calendar/publications/" + p.ID
	form := calendarScheduleForm(server, p)
	form.Set("action", "unschedule")
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, user)
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookie.Result().Cookies() {
		req.AddCookie(c)
	}
	result := httptest.NewRecorder()
	server.Routes().ServeHTTP(result, req)
	if result.Code != 400 {
		t.Fatalf("missing CSRF accepted: %d", result.Code)
	}
	result = editorialRequest(t, server, user, "POST", path, form)
	if result.Code != 200 {
		t.Fatalf("unschedule failed: %d %s", result.Code, result.Body.String())
	}
	saved, _ := store.GetByID(context.Background(), p.ID)
	if saved.Status != StatusDraft || !saved.PublishAt.Equal(*p.PublishAt) || len(publicationCalendarEvents(saved, nil, time.Now())) != 0 {
		t.Fatal("unschedule lost proposed timing or retained a live entry")
	}
}

func TestCalendarEditTimezoneAndReturnURL(t *testing.T) {
	server, _, _ := calendarScheduledFixture(t)
	server.location, _ = time.LoadLocation("America/Chicago")
	// The second occurrence of 01:30 must not change when untouched.
	previous := calendarInstant(t, "2035-11-04T07:30:25Z")
	value := server.calendarLocalTime(&previous)
	at, err := server.calendarFormTime(value, &previous)
	if err != nil || !at.Equal(previous) {
		t.Fatal("unchanged field moved to another instant")
	}
	if _, err := server.calendarFormTime("2035-03-11T02:30", nil); err == nil {
		t.Fatal("nonexistent daylight-saving time accepted")
	}
	for _, input := range []string{"https://evil.example/studio/calendar", "//evil.example/studio/calendar", "/studio/other", "javascript:alert(1)"} {
		if !strings.HasPrefix(calendarReturnURL(input, "Saved"), "/studio/calendar?") {
			t.Fatalf("unsafe return URL accepted: %s", input)
		}
	}
}

func TestCalendarWeeklyDigestEditing(t *testing.T) {
	server, store, _ := calendarScheduledFixture(t)
	s := &WeeklyDigestSchedule{Stream: SeriesDeepDives.NewsletterStream(), Enabled: true, Weekday: time.Friday, Hour: 9, Timezone: server.config.EditorialTimezone, UpdatedBy: "editor"}
	if err := store.SaveWeeklyDigestSchedule(context.Background(), s, 0, time.Now()); err != nil {
		t.Fatal(err)
	}
	path := "/studio/calendar/digests/" + s.Stream
	form := url.Values{"version": {"1"}, "weekday": {"1"}, "time": {"10:30"}, "enabled": {"1"}}
	reporter := editorialUser("reporter", "insider-reporter")
	response := editorialRequest(t, server, reporter, "GET", path, nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"can_edit":false`) {
		t.Fatalf("reporter digest view: %d %s", response.Code, response.Body.String())
	}
	response = editorialRequest(t, server, reporter, "POST", path, form)
	if response.Code != 403 {
		t.Fatal("reporter changed weekly cadence")
	}
	editor := editorialUser("editor", "insider-editor")
	response = editorialRequest(t, server, editor, "POST", path, form)
	if response.Code != 200 {
		t.Fatalf("digest save failed: %d %s", response.Code, response.Body.String())
	}
	schedules, _ := store.WeeklyDigestSchedules(context.Background())
	if len(schedules) != 1 || schedules[0].Weekday != time.Monday || schedules[0].Hour != 10 || schedules[0].Minute != 30 {
		t.Fatalf("wrong recurring schedule: %+v", schedules)
	}
	response = editorialRequest(t, server, editor, "POST", path, form)
	if response.Code != 412 {
		t.Fatal("stale weekly form overwrote a newer schedule")
	}
	form.Set("version", "2")
	form.Del("enabled")
	response = editorialRequest(t, server, editor, "POST", path, form)
	if response.Code != 200 {
		t.Fatalf("pause failed: %d %s", response.Code, response.Body.String())
	}
	schedules, _ = store.WeeklyDigestSchedules(context.Background())
	if schedules[0].Enabled {
		t.Fatal("weekly schedule was not paused")
	}
}
