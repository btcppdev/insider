package insider

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func calendarInstant(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestCalendarRangesAndNavigation(t *testing.T) {
	loc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	now := calendarInstant(t, "2026-03-08T08:00:00Z")
	for _, tc := range []struct {
		date, view, start, end string
		days                   int
	}{
		{"2026-03-08", "week", "2026-03-02", "2026-03-09", 7},
		{"2028-02-29", "month", "2028-02-01", "2028-03-01", 35},
		{"2026-12-31", "week", "2026-12-28", "2027-01-04", 7},
		{"2026-11-18", "agenda", "2026-11-01", "2026-12-01", 42},
	} {
		c, err := newPublicationCalendar(url.Values{"date": {tc.date}, "view": {tc.view}, "q": {"Core & policy"}, "channel": {"email"}}, now, loc)
		if err != nil {
			t.Fatal(err)
		}
		c.populate(nil, now)
		if c.Start.Format("2006-01-02") != tc.start || c.End.Format("2006-01-02") != tc.end || len(c.Days) != tc.days {
			t.Fatalf("range %s/%s: %s to %s, %d days", tc.date, tc.view, c.Start, c.End, len(c.Days))
		}
		if c.GridStart.Weekday() != time.Monday || c.GridEnd.Weekday() != time.Monday {
			t.Fatal("calendar does not contain complete Monday–Sunday weeks")
		}
		for _, link := range []string{c.NextURL, c.PreviousURL, c.TodayURL, c.Modes[0].URL} {
			u, _ := url.Parse(link)
			if u.Query().Get("q") != "Core & policy" || u.Query().Get("channel") != "email" {
				t.Fatalf("navigation lost filters: %s", link)
			}
		}
	}
	for _, query := range []url.Values{{"date": {"2026-02-30"}}, {"date": {"0000-01-01"}}, {"view": {"year"}}, {"channel": {"invalid"}}} {
		if _, err := newPublicationCalendar(query, now, loc); err == nil {
			t.Fatalf("accepted invalid query %v", query)
		}
	}
}

func TestCalendarSeparatesPublicationAndEmailAndUsesDeliveryEvidence(t *testing.T) {
	now := calendarInstant(t, "2026-11-18T12:00:00Z")
	web, email := now.Add(12*time.Hour), now.Add(36*time.Hour)
	p := &Publication{ID: "post", Title: "A scheduled story", Kind: KindArticle, Status: StatusScheduled, PublishAt: &web, EmailSendAt: &email, Destinations: []Destination{DestinationWeb, DestinationEmail}}
	events := publicationCalendarEvents(p, nil, now)
	if len(events) != 2 || !events[0].At.Equal(web) || !events[1].At.Equal(email) || events[1].Channel != "email" {
		t.Fatalf("separate send times lost: %+v", events)
	}
	canceled := &Delivery{Destination: DestinationEmail, Status: DeliveryCanceled}
	if got := publicationCalendarEvents(p, []*Delivery{canceled}, now); len(got) != 1 || got[0].Channel != "web" {
		t.Fatalf("canceled email still scheduled: %+v", got)
	}
	p.Status, p.PublishedAt = StatusPublished, &now
	accepted := &Delivery{Destination: DestinationEmail, Status: DeliveryAccepted, CompletedAt: &web}
	got := publicationCalendarEvents(p, []*Delivery{accepted}, email.Add(time.Hour))
	if len(got) != 2 || got[1].Status != "Accepted by mailer" || !got[1].At.Equal(web) {
		t.Fatalf("accepted email misrepresented: %+v", got)
	}
	if got := publicationCalendarEvents(p, nil, email.Add(time.Hour)); len(got) != 1 {
		t.Fatalf("invented historical send: %+v", got)
	}
	p.Status = StatusDraft
	if got := publicationCalendarEvents(p, nil, now); len(got) != 0 {
		t.Fatal("draft with tentative date appears scheduled")
	}
}

func TestCalendarOnlyIncludesSelectedDestinationsAndAutomaticPodcastFeed(t *testing.T) {
	now := calendarInstant(t, "2026-11-18T12:00:00Z")
	at := now.Add(time.Hour)
	for _, tc := range []struct {
		name     string
		kind     ContentKind
		access   AccessLevel
		selected []Destination
		want     string
	}{
		{"website only", KindArticle, AccessPublic, nil, "web"},
		{"nostr only distribution", KindArticle, AccessPublic, []Destination{DestinationNostr}, "web,nostr"},
		{"x without email", KindArticle, AccessPublic, []Destination{DestinationWeb, DestinationX}, "web,x"},
		{"youtube without other socials", KindVideo, AccessPublic, []Destination{DestinationYouTube}, "web,youtube"},
		{"selected subset", KindArticle, AccessPublic, []Destination{DestinationEmail, DestinationNostr}, "web,email,nostr"},
		{"public podcast feed is automatic", KindPodcast, AccessPublic, []Destination{DestinationNostr}, "web,nostr,podcast_rss"},
		{"private podcast never enters public feed", KindPodcast, AccessMembers, []Destination{DestinationPodcast}, "web"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &Publication{ID: "post", Title: "Selective distribution", Kind: tc.kind, Access: tc.access, Status: StatusScheduled, PublishAt: &at, Destinations: tc.selected}
			// Even a stale delivery for a deselected channel must not add it back.
			events := publicationCalendarEvents(p, []*Delivery{{Destination: DestinationEmail, Status: DeliveryPending}}, now)
			var channels []string
			for _, event := range events {
				channels = append(channels, event.Channel)
				if event.Label == "" {
					t.Fatal("unlabeled destination")
				}
			}
			if strings.Join(channels, ",") != tc.want {
				t.Fatalf("destinations %v: got %v, want %s", tc.selected, channels, tc.want)
			}
		})
	}
}

func TestCalendarExternalDeliveryTimesAndStates(t *testing.T) {
	now := calendarInstant(t, "2026-11-18T12:00:00Z")
	published, retry, completed := now.Add(-time.Hour), now.Add(2*time.Hour), now.Add(-30*time.Minute)
	p := &Publication{ID: "post", Kind: KindArticle, Status: StatusPublished, PublishedAt: &published, Destinations: []Destination{DestinationNostr, DestinationX}}
	events := publicationCalendarEvents(p, []*Delivery{
		{Destination: DestinationNostr, Status: DeliveryPending, AvailableAt: retry},
		{Destination: DestinationX, Status: DeliveryCanceled},
	}, now)
	if len(events) != 2 || events[1].Channel != "nostr" || events[1].Status != "Queued" || !events[1].At.Equal(retry) {
		t.Fatalf("queued retry/cancellation misrepresented: %+v", events)
	}
	events = publicationCalendarEvents(p, []*Delivery{{Destination: DestinationNostr, Status: DeliveryPublished, CompletedAt: &completed}}, now)
	if len(events) != 2 || events[1].Status != "Published" || !events[1].At.Equal(completed) {
		t.Fatalf("completion evidence lost, or invented X delivery: %+v", events)
	}
	p.Kind, p.Status, p.PublishAt, p.Destinations = KindVideo, StatusScheduled, &retry, []Destination{DestinationYouTube}
	events = publicationCalendarEvents(p, nil, now)
	if len(events) != 2 || events[1].Status != "Upload scheduled" || events[1].TimingNote == "" {
		t.Fatalf("YouTube upload presented as exact release: %+v", events)
	}
	p.Status = StatusPublished
	events = publicationCalendarEvents(p, []*Delivery{{Destination: DestinationYouTube, Status: DeliveryPublished, CompletedAt: &completed}}, now)
	if len(events) != 2 || events[1].Status != "Published" || events[1].TimingNote != "" || !events[1].At.Equal(completed) {
		t.Fatalf("confirmed YouTube publication mislabeled: %+v", events)
	}
}

func TestCalendarDigestIsLabeledEmailOnly(t *testing.T) {
	now := calendarInstant(t, "2026-11-18T12:00:00Z")
	at := now.Add(time.Hour)
	p := &Publication{ID: "digest", Kind: KindDigest, Status: StatusPublished, PublishedAt: &now, EmailSendAt: &at, Destinations: []Destination{DestinationEmail}}
	events := publicationCalendarEvents(p, nil, now)
	if len(events) != 1 || events[0].Channel != "digest" || !strings.HasPrefix(events[0].Label, "Email") {
		t.Fatalf("digest destination ambiguous: %+v", events)
	}
}

func TestCalendarFiltersAndLoadsNonEmailDestinations(t *testing.T) {
	server, store, owned, _ := editorialFixture(t)
	now := time.Now()
	at := now.Add(time.Hour)
	owned.Status, owned.PublishAt = StatusScheduled, &at
	owned.Destinations = []Destination{DestinationNostr, DestinationX}
	if err := store.Save(context.Background(), owned); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceDeliveries(context.Background(), owned.ID, []*Delivery{{Destination: DestinationX, Status: DeliveryCanceled}}); err != nil {
		t.Fatal(err)
	}
	reporter := editorialUser("reporter", "insider-reporter")
	for _, channel := range []string{"nostr", "x", "youtube", "podcast_rss"} {
		c, err := newPublicationCalendar(url.Values{"date": {at.In(server.location).Format("2006-01-02")}, "channel": {channel}}, now, server.location)
		if err != nil {
			t.Fatal(err)
		}
		events, err := server.calendarEvents(context.Background(), reporter, c, now)
		if err != nil {
			t.Fatal(err)
		}
		c.populate(events, now)
		want := 0
		if channel == "nostr" {
			want = 1
		}
		if c.Count != want {
			t.Fatalf("%s count = %d, want %d", channel, c.Count, want)
		}
	}
	response := editorialRequest(t, server, reporter, "GET", calendarURL(at, "week", "", "nostr"), nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), `Destination: </span>Nostr`) {
		t.Fatalf("Nostr card has no destination label: %d %s", response.Code, response.Body.String())
	}
}

func TestCalendarGroupsByLocalDateAndSortsTimes(t *testing.T) {
	loc, _ := time.LoadLocation("America/Chicago")
	now := calendarInstant(t, "2026-11-18T12:00:00Z")
	c, _ := newPublicationCalendar(url.Values{"date": {"2026-11-18"}, "channel": {"email"}}, now, loc)
	c.populate([]calendarEvent{
		{Title: "Later", Channel: "email", At: calendarInstant(t, "2026-11-19T05:30:00Z")},
		{Title: "Earlier", Channel: "email", At: calendarInstant(t, "2026-11-18T15:00:00Z")},
		{Title: "Excluded channel", Channel: "web", At: now},
		{Title: "Excluded month", Channel: "email", At: calendarInstant(t, "2026-12-02T15:00:00Z")},
	}, now)
	if c.Count != 2 || len(c.Agenda) != 1 || c.Agenda[0].Date.Day() != 18 || !c.Agenda[0].Today {
		t.Fatalf("incorrect local date grouping: %+v", c)
	}
	if c.Agenda[0].Events[0].Title != "Earlier" || c.Agenda[0].Events[1].At.Format("15:04 MST") != "23:30 CST" {
		t.Fatalf("incorrect local chronological order: %+v", c.Agenda[0].Events)
	}
}

func TestCalendarBusyDayKeepsCompleteAgenda(t *testing.T) {
	now := calendarInstant(t, "2026-11-18T12:00:00Z")
	for _, mode := range []string{"month", "week", "agenda"} {
		c, _ := newPublicationCalendar(url.Values{"view": {mode}}, now, time.UTC)
		var events []calendarEvent
		for i := 0; i < 7; i++ {
			events = append(events, calendarEvent{At: now.Add(time.Duration(i) * time.Hour), Title: "Story", Channel: "web"})
		}
		c.populate(events, now)
		if c.Count != 7 {
			t.Fatal("busy day lost entries")
		}
		for _, day := range c.Agenda {
			if day.Today {
				if len(day.Events) != 7 || (mode == "month" && (len(day.GridEvents) != 2 || day.More != 5)) || (mode == "week" && len(day.GridEvents) != 7) {
					t.Fatalf("incomplete busy day in %s: %+v", mode, day)
				}
			}
		}
	}
}

func TestCalendarRecurringDigestsAcrossDSTAndNoHistoricalProjection(t *testing.T) {
	server, store, _, _ := editorialFixture(t)
	now := calendarInstant(t, "2026-03-01T12:00:00Z")
	schedule := &WeeklyDigestSchedule{Stream: SeriesDeepDives.NewsletterStream(), Enabled: true, Weekday: time.Sunday, Hour: 2, Minute: 30, Timezone: "America/Chicago", UpdatedBy: "editor"}
	if err := store.SaveWeeklyDigestSchedule(context.Background(), schedule, 0, now); err != nil {
		t.Fatal(err)
	}
	c, _ := newPublicationCalendar(url.Values{"date": {"2026-03-08"}}, now, server.location)
	events, err := server.calendarEvents(context.Background(), editorialUser("reporter", "insider-reporter"), c, now)
	if err != nil {
		t.Fatal(err)
	}
	var instants []string
	for _, event := range events {
		if event.Recurring {
			instants = append(instants, event.At.UTC().Format(time.RFC3339))
		}
	}
	joined := strings.Join(instants, ",")
	if !strings.Contains(joined, "2026-03-08T08:00:00Z") || !strings.Contains(joined, "2026-03-15T07:30:00Z") {
		t.Fatalf("recurrence drifted at DST: %s", joined)
	}
	past, _ := newPublicationCalendar(url.Values{"date": {"2026-01-01"}}, now, server.location)
	historical, err := server.calendarEvents(context.Background(), editorialUser("reporter", "insider-reporter"), past, now)
	if err != nil || len(historical) != 0 {
		t.Fatalf("invented historical recurring sends: %+v, %v", historical, err)
	}
}

func TestCalendarHTTPPermissionsFiltersAndEscaping(t *testing.T) {
	server, store, owned, other := editorialFixture(t)
	now := time.Now().In(server.location)
	at := now.Add(time.Hour)
	owned.Title = `<script>alert("calendar")</script>`
	for _, p := range []*Publication{owned, other} {
		p.Status, p.PublishAt = StatusScheduled, &at
		if err := store.Save(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	path := calendarURL(at, "month", "", "")
	contributor := editorialUser("contributor", "insider-contributor")
	response := editorialRequest(t, server, contributor, "GET", path, nil)
	body := response.Body.String()
	if response.Code != 200 || strings.Contains(body, other.Title) || strings.Contains(body, owned.Title) || !strings.Contains(body, "&lt;script&gt;") || strings.Contains(body, "New story") {
		t.Fatalf("calendar permission/escaping failure: %d %s", response.Code, body)
	}
	if !strings.Contains(response.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("private schedule response is cacheable")
	}
	reporter := editorialUser("reporter", "insider-reporter")
	response = editorialRequest(t, server, reporter, "GET", path, nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), other.Title) {
		t.Fatal("reporter cannot see the shared calendar")
	}
	response = editorialRequest(t, server, reporter, "GET", calendarURL(at, "agenda", "Unassigned", "web"), nil)
	if !strings.Contains(response.Body.String(), other.Title) || strings.Contains(response.Body.String(), "&lt;script&gt;") {
		t.Fatal("calendar search does not filter entries")
	}
	if got := editorialRequest(t, server, editorialUser("reader", "reader"), "GET", path, nil); got.Code != 403 {
		t.Fatalf("reader accessed editorial calendar: %d", got.Code)
	}
	if got := editorialRequest(t, server, reporter, "GET", "/studio/calendar?date=2026-13-01", nil); got.Code != 400 {
		t.Fatalf("invalid date response: %d", got.Code)
	}
}

func TestCalendarLoginRetainsViewAndFilters(t *testing.T) {
	server, _, _, _ := editorialFixture(t)
	want := "/studio/calendar?view=week&date=2026-11-18&channel=email&q=Core"
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest("GET", want, nil))
	if response.Code != 303 {
		t.Fatalf("unauthenticated calendar: %d", response.Code)
	}
	login, err := url.Parse(response.Header().Get("Location"))
	if err != nil || login.Path != "/auth/login" || login.Query().Get("return_to") != want {
		t.Fatalf("lost calendar destination: %s", response.Header().Get("Location"))
	}
	response = httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest("GET", login.String(), nil))
	demo := response.Header().Get("Location")
	response = httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest("GET", demo, nil))
	if response.Header().Get("Location") != want {
		t.Fatalf("login did not restore calendar: %s", response.Header().Get("Location"))
	}
}
