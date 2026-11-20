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

type calendarEvent struct {
	Title, URL, Channel, Label, Status, Authors, Kind string
	EditURL                                           string
	TimingNote                                        string
	At                                                time.Time
	Recurring, Overdue                                bool
}

type calendarDay struct {
	Date            time.Time
	URL             string
	Today, InPeriod bool
	Events          []calendarEvent
	GridEvents      []calendarEvent
	More            int
}

type publicationCalendar struct {
	View, Query, Channel, Date, Label       string
	PreviousURL, NextURL, TodayURL, ListURL string
	Start, End, GridStart, GridEnd          time.Time
	Modes                                   []studioFilter
	Days, Agenda                            []calendarDay
	Count                                   int
	HasRecurring                            bool
	Channels                                []studioFilter
	ChannelLabel                            string
}

var calendarChannels = []struct{ value, label string }{
	{"web", "Website"}, {"email", "Email"}, {"digest", "Email · weekly digest"},
	{"nostr", "Nostr"}, {"x", "X"}, {"youtube", "YouTube"}, {"podcast_rss", "Podcast RSS"},
}

func calendarChannelLabel(channel string) string {
	for _, choice := range calendarChannels {
		if choice.value == channel {
			return choice.label
		}
	}
	return ""
}

func calendarURL(date time.Time, view, query, channel string) string {
	values := url.Values{"date": {date.Format("2006-01-02")}, "view": {view}}
	if query != "" {
		values.Set("q", query)
	}
	if channel != "" {
		values.Set("channel", channel)
	}
	return "/studio/calendar?" + values.Encode()
}

func newPublicationCalendar(values url.Values, now time.Time, loc *time.Location) (*publicationCalendar, error) {
	view := values.Get("view")
	if view == "" {
		view = "month"
	}
	if view != "month" && view != "week" && view != "agenda" {
		return nil, fmt.Errorf("choose month, week, or agenda")
	}
	channel := values.Get("channel")
	if channel != "" && calendarChannelLabel(channel) == "" {
		return nil, fmt.Errorf("unknown calendar channel")
	}
	date := now.In(loc)
	if value := values.Get("date"); value != "" {
		var err error
		date, err = time.ParseInLocation("2006-01-02", value, loc)
		if err != nil || date.Year() < 1900 || date.Year() > 9998 {
			return nil, fmt.Errorf("choose a valid calendar date between 1900 and 9998")
		}
	}
	date = time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, loc)
	c := &publicationCalendar{View: view, Query: strings.TrimSpace(values.Get("q")), Channel: channel, Date: date.Format("2006-01-02")}
	c.ChannelLabel = calendarChannelLabel(channel)
	for _, choice := range calendarChannels {
		c.Channels = append(c.Channels, studioFilter{Value: choice.value, Label: choice.label, Active: choice.value == channel})
	}
	c.Start = time.Date(date.Year(), date.Month(), 1, 0, 0, 0, 0, loc)
	c.End = c.Start.AddDate(0, 1, 0)
	c.Label = date.Format("January 2006")
	previous, next := c.Start.AddDate(0, -1, 0), c.End
	if view == "week" {
		c.Start = date.AddDate(0, 0, -(int(date.Weekday())+6)%7)
		c.End = c.Start.AddDate(0, 0, 7)
		c.Label = c.Start.Format("Jan 2") + " – " + c.End.AddDate(0, 0, -1).Format("Jan 2, 2006")
		previous, next = c.Start.AddDate(0, 0, -7), c.End
	}
	c.GridStart = c.Start.AddDate(0, 0, -(int(c.Start.Weekday())+6)%7)
	c.GridEnd = c.End.AddDate(0, 0, (7-(int(c.End.Weekday())+6)%7)%7)
	c.PreviousURL = calendarURL(previous, view, c.Query, channel)
	c.NextURL = calendarURL(next, view, c.Query, channel)
	c.TodayURL = calendarURL(now.In(loc), view, c.Query, channel)
	c.ListURL = "/studio?" + url.Values{"status": {"scheduled"}, "q": {c.Query}}.Encode()
	for _, mode := range []struct{ value, label string }{{"month", "Month"}, {"week", "Week"}, {"agenda", "Agenda"}} {
		c.Modes = append(c.Modes, studioFilter{Value: mode.value, Label: mode.label, URL: calendarURL(date, mode.value, c.Query, channel), Active: mode.value == view})
	}
	return c, nil
}

func (server *Server) calendar(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	now := time.Now()
	view, err := newPublicationCalendar(r.URL.Query(), now, server.location)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	events, err := server.calendarEvents(r.Context(), user, view, now)
	if err != nil {
		server.internalError(w, err)
		return
	}
	view.populate(events, now)
	server.render(w, r, "calendar.tmpl", pageData{Title: "Publication calendar · Insider Studio", Calendar: view, User: user, Notice: r.URL.Query().Get("notice")})
}

func (server *Server) calendarEvents(ctx context.Context, user *User, view *publicationCalendar, now time.Time) ([]calendarEvent, error) {
	publications, err := server.store.List(ctx, true)
	if err != nil {
		return nil, err
	}
	var events []calendarEvent
	for _, p := range publications {
		if !user.CanViewPublication(p) || (p.Status != StatusScheduled && p.Status != StatusPublished) {
			continue
		}
		if view.Query != "" && !strings.Contains(strings.ToLower(p.Title+" "+p.Dek+" "+strings.Join(p.Tags, " ")), strings.ToLower(view.Query)) {
			continue
		}
		deliveries, err := server.store.Deliveries(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		events = append(events, publicationCalendarEvents(p, deliveries, now)...)
	}
	if user.CanReport() {
		schedules, err := server.store.WeeklyDigestSchedules(ctx)
		if err != nil {
			return nil, err
		}
		for _, schedule := range schedules {
			stream, ok := newsletterStream(schedule.Stream)
			if !ok || !schedule.Enabled || schedule.NextSendAt.IsZero() {
				continue
			}
			if view.Query != "" && !strings.Contains(strings.ToLower(stream.Name+" weekly digest"), strings.ToLower(view.Query)) {
				continue
			}
			// Start at the actual next job, then project only future occurrences.
			// Jump directly into the visible range instead of walking old weeks.
			at := schedule.NextSendAt
			if at.Before(view.GridStart) {
				after := view.GridStart.Add(-time.Nanosecond)
				if now.After(after) {
					after = now
				}
				at = schedule.NextAfter(after)
			}
			for at.Before(view.GridEnd) {
				status := "Weekly slot"
				overdue := at.Before(now)
				if overdue {
					status = "Awaiting roundup"
				}
				events = append(events, calendarEvent{Title: stream.Name, URL: "/studio/digests", EditURL: "/studio/calendar/digests/" + url.PathEscape(schedule.Stream), Channel: "digest", Label: calendarChannelLabel("digest"), Kind: "Roundup", Status: status, At: at, Recurring: true, Overdue: overdue})
				after := at
				if now.After(after) {
					after = now // The worker catches up once, not once per missed week.
				}
				at = schedule.NextAfter(after)
			}
		}
	}
	return events, nil
}

func publicationCalendarEvents(p *Publication, deliveries []*Delivery, now time.Time) []calendarEvent {
	if p.Status != StatusScheduled && p.Status != StatusPublished {
		return nil
	}
	names := make([]string, 0, len(p.Authors))
	for _, author := range p.Authors {
		names = append(names, author.Name)
	}
	base := calendarEvent{Title: p.Title, URL: "/studio/articles/" + url.PathEscape(p.ID) + "/edit", EditURL: "/studio/calendar/publications/" + url.PathEscape(p.ID), Authors: strings.Join(names, ", "), Kind: string(p.Kind)}
	var events []calendarEvent
	publicationAt := p.PublishAt
	if p.Status == StatusPublished {
		publicationAt = p.PublishedAt
	}
	eligibilityAt := now
	if publicationAt != nil {
		eligibilityAt = *publicationAt
	}
	byDestination := make(map[Destination]*Delivery)
	for _, delivery := range deliveries {
		byDestination[delivery.Destination] = delivery
	}
	for _, destination := range publicationDestinations(p, eligibilityAt) {
		event := base
		event.Channel = string(destination)
		if destination == DestinationEmail && p.Kind == KindDigest {
			event.Channel = "digest"
		}
		event.Label = calendarChannelLabel(event.Channel)
		if destination == DestinationX && p.XFormat == "article" {
			event.Label = "X Article"
		}
		event.Status = "Scheduled"
		at := publicationAt
		if destination == DestinationEmail && p.EmailSendAt != nil && (at == nil || p.EmailSendAt.After(*at)) {
			at = p.EmailSendAt
		}
		native := destination == DestinationWeb || destination == DestinationPodcast
		if native {
			if p.Status == StatusPublished {
				event.Status = "Published"
			}
		} else if delivery := byDestination[destination]; delivery != nil {
			switch delivery.Status {
			case DeliveryCanceled:
				continue
			case DeliveryAccepted, DeliveryPublished:
				at = delivery.CompletedAt
				if at == nil {
					at = &delivery.UpdatedAt
				}
				event.Status = "Published"
				if destination == DestinationEmail {
					event.Status = "Sent"
				}
				if delivery.Status == DeliveryAccepted {
					event.Status = "Accepted by platform"
					if destination == DestinationEmail {
						event.Status = "Accepted by mailer"
					}
				}
			default:
				// Pending retries can be later than the original publication slot.
				if at == nil || delivery.AvailableAt.After(*at) {
					at = &delivery.AvailableAt
				}
				event.Status = "Queued"
				switch delivery.Status {
				case DeliveryFailed:
					event.Status = "Delivery failed"
				case DeliveryWaitingConfig:
					event.Status = "Not connected"
				case DeliveryNeedsReview:
					event.Status = "Needs review"
				case DeliveryProcessing:
					event.Status = "Sending"
				}
			}
		} else if p.Status == StatusPublished && (at == nil || !at.After(now)) {
			// A selected channel alone is not evidence of a historical send.
			continue
		}
		if at == nil || at.IsZero() {
			continue
		}
		event.At = *at
		if destination == DestinationYouTube && event.Status != "Published" {
			event.TimingNote = "Public after YouTube processing"
			if event.Status == "Scheduled" {
				event.Status = "Upload scheduled"
			} else if event.Status == "Sending" || event.Status == "Queued" {
				event.Status = "Upload / processing queued"
			}
		}
		if destination == DestinationPodcast {
			event.TimingNote = "Podcast apps update from this feed"
		}
		if at.Before(now) && (event.Status == "Scheduled" || event.Status == "Upload scheduled") {
			event.Overdue = true
			switch destination {
			case DestinationWeb, DestinationPodcast:
				event.Status = "Awaiting publication"
			case DestinationEmail:
				event.Status = "Awaiting email"
			case DestinationYouTube:
				event.Status = "Awaiting upload"
			default:
				event.Status = "Awaiting delivery"
			}
		}
		events = append(events, event)
	}
	return events
}

func (c *publicationCalendar) populate(events []calendarEvent, now time.Time) {
	byDay := make(map[string][]calendarEvent)
	for _, event := range events {
		if event.At.Before(c.GridStart) || !event.At.Before(c.GridEnd) || (c.Channel != "" && event.Channel != c.Channel) {
			continue
		}
		event.At = event.At.In(c.Start.Location())
		key := event.At.Format("2006-01-02")
		byDay[key] = append(byDay[key], event)
		if !event.At.Before(c.Start) && event.At.Before(c.End) {
			c.Count++
			c.HasRecurring = c.HasRecurring || event.Recurring
		}
	}
	today := now.In(c.Start.Location()).Format("2006-01-02")
	for date := c.GridStart; date.Before(c.GridEnd); date = date.AddDate(0, 0, 1) {
		key := date.Format("2006-01-02")
		day := calendarDay{Date: date, Today: key == today, InPeriod: !date.Before(c.Start) && date.Before(c.End), Events: byDay[key], URL: calendarURL(date, "week", c.Query, c.Channel)}
		sort.SliceStable(day.Events, func(i, j int) bool {
			if !day.Events[i].At.Equal(day.Events[j].At) {
				return day.Events[i].At.Before(day.Events[j].At)
			}
			return day.Events[i].Channel+day.Events[i].Title+day.Events[i].URL < day.Events[j].Channel+day.Events[j].Title+day.Events[j].URL
		})
		day.GridEvents = day.Events
		if c.View == "month" && len(day.Events) > 2 {
			day.GridEvents, day.More = day.Events[:2], len(day.Events)-2
		}
		c.Days = append(c.Days, day)
		if day.InPeriod && (len(day.Events) > 0 || c.View == "week") {
			c.Agenda = append(c.Agenda, day)
		}
	}
}
