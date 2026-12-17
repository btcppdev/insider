package insider

import (
	"context"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestDailyReachMemory(t *testing.T)   { testDailyReachStore(t, NewMemoryStore()) }
func TestDailyReachPostgres(t *testing.T) { testDailyReachStore(t, sessionTestStore(t)) }

func testDailyReachStore(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 7)
	p := testPublication()
	p.ID, p.Slug = "", "daily-"+randomID()
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	other := testPublication()
	other.ID, other.Slug = "", "other-daily-"+randomID()
	if err := store.Save(ctx, other); err != nil {
		t.Fatal(err)
	}
	for _, view := range []ArticleView{
		{PublicationID: p.ID, Nonce: randomUUID(), Kind: "full", At: start.Add(-time.Nanosecond)},
		{PublicationID: p.ID, Nonce: randomUUID(), Kind: "full", At: start},
		{PublicationID: p.ID, Nonce: randomUUID(), Kind: "preview", At: start.Add(23 * time.Hour)},
		{PublicationID: p.ID, Nonce: randomUUID(), Kind: "full", At: start.AddDate(0, 0, 6).Add(23 * time.Hour)},
		{PublicationID: p.ID, Nonce: randomUUID(), Kind: "full", At: end},
		{PublicationID: other.ID, Nonce: randomUUID(), Kind: "full", At: start},
	} {
		for range 2 {
			if err := store.RecordArticleView(ctx, view); err != nil {
				t.Fatal(err)
			}
		}
	}
	// UTC, not the sender's timezone, determines the day. Reopens are counted.
	at := start.AddDate(0, 0, 2).In(time.FixedZone("west", -8*3600))
	for _, event := range []OpenEvent{
		{PublicationID: p.ID, TokenHash: "same-message", OpenedAt: at},
		{PublicationID: p.ID, TokenHash: "same-message", OpenedAt: at.Add(time.Hour)},
		{PublicationID: p.ID, TokenHash: "same-message", OpenedAt: at.AddDate(0, 0, 1)},
		{PublicationID: p.ID, TokenHash: "outside", OpenedAt: end},
		{PublicationID: other.ID, TokenHash: "other-message", OpenedAt: at},
	} {
		if err := store.RecordOpen(ctx, event); err != nil {
			t.Fatal(err)
		}
	}
	// Clearing short-lived deduplication receipts must not erase chart history.
	if err := store.PruneArticleViewReceipts(ctx, end.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	days, err := store.DailyReach(ctx, []string{p.ID, p.ID}, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(days) != 7 {
		t.Fatal("missing empty days", days)
	}
	for i, d := range days {
		want := ReachDay{Day: start.AddDate(0, 0, i)}
		switch i {
		case 0:
			want.FullViews = 1
			want.PreviewViews = 1
		case 2:
			want.EmailOpens = 2
		case 3:
			want.EmailOpens = 1
		case 6:
			want.FullViews = 1
		}
		if !d.Day.Equal(want.Day) || d.FullViews != want.FullViews || d.PreviewViews != want.PreviewViews || d.EmailOpens != want.EmailOpens {
			t.Fatalf("day %d got %+v want %+v", i, d, want)
		}
	}
	all, err := store.DailyReach(ctx, []string{p.ID, other.ID}, start, end)
	if err != nil || all[0].FullViews != 2 || all[2].EmailOpens != 3 {
		t.Fatal("wrong combined scope", all, err)
	}
	empty, err := store.DailyReach(ctx, nil, start, end)
	if err != nil || len(empty) != 7 || empty[0].FullViews != 0 || empty[2].EmailOpens != 0 {
		t.Fatal("empty scope exposed counts", empty, err)
	}
	for _, window := range [][2]time.Time{{end, start}, {start, start}, {start, start.AddDate(0, 0, 91)}, {start.Add(time.Hour), end}} {
		if _, err := store.DailyReach(ctx, []string{p.ID}, window[0], window[1]); err == nil {
			t.Fatal("invalid range accepted", window)
		}
	}
}

func TestReachChartRangeAndFilters(t *testing.T) {
	now := time.Date(2026, 12, 18, 22, 10, 0, 0, time.FixedZone("west", -8*3600))
	r := httptest.NewRequest("GET", "/studio/reach?days=7&metric=email&author=a%26b&q=Bitcoin+%26+privacy", nil)
	start, end := reachWindow(r, now)
	if start.Format(time.DateOnly) != "2026-12-13" || end.Format(time.DateOnly) != "2026-12-20" {
		t.Fatal("wrong UTC bounds", start, end)
	}
	days, _ := reachDays(start, end)
	days[0].EmailOpens = 1001
	days[0].FullViews = 12
	c := makeReachChart(r, days)
	if c.Days != 7 || c.Metric != "email" || c.Total != "1,001" || c.AxisTop != "2,000" || c.Bars[0].Height != "50.050" || !c.HasCounts {
		t.Fatalf("bad chart %+v", c)
	}
	for _, option := range append(c.Ranges, c.Metrics...) {
		u, err := url.Parse(option.URL)
		if err != nil || u.Path != "/studio/reach" || u.Query().Get("author") != "a&b" || u.Query().Get("q") != "Bitcoin & privacy" {
			t.Fatal("filters lost", option)
		}
	}
	r = httptest.NewRequest("GET", "/studio/reach?days=999999&metric=unknown", nil)
	start, end = reachWindow(r, now)
	days, _ = reachDays(start, end)
	c = makeReachChart(r, days)
	if c.Days != 30 || c.Metric != "full" || c.HasCounts || c.AxisTop != "4" {
		t.Fatal("bad defaults", c)
	}
}

func TestReachChartAuthorizationAndRendering(t *testing.T) {
	p := testPublication()
	p.Authors = []Author{{PersonID: "writer", Name: "Writer"}}
	other := clonePublication(p)
	other.ID, other.Slug, other.Authors = "someone-elses", "someone-elses", []Author{{PersonID: "else", Name: "Else"}}
	s := reachTestServer(p, other)
	for i := 0; i < 9; i++ {
		id := other.ID
		if i == 0 {
			id = p.ID
		}
		if err := s.store.RecordArticleView(context.Background(), ArticleView{PublicationID: id, Nonce: randomUUID(), Kind: "full", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	cookies := reachSession(t, s, &User{Author: Author{PersonID: "writer"}, Roles: []string{"insider-reporter"}})
	for _, path := range []string{"/studio/reach?days=7", "/studio/articles/" + p.ID + "/reach?days=7"} {
		w := reachGet(s, path, cookies)
		body := w.Body.String()
		if w.Code != 200 || strings.Count(body, `data-day=`) != 7 || !strings.Contains(body, `data-count="1"`) || strings.Contains(body, `data-count="8"`) || strings.Contains(body, "ZgotmplZ") || !strings.Contains(body, "Lifetime totals") {
			t.Fatal("wrong chart or scope", w.Code, body)
		}
	}
	w := reachGet(s, "/studio/reach?days=90&metric=email", cookies)
	if w.Code != 200 || strings.Count(w.Body.String(), `data-day=`) != 90 || !strings.Contains(w.Body.String(), "No recorded activity") {
		t.Fatal("missing empty state", w.Code)
	}
}
