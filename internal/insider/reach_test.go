package insider

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestArticleReachMemory(t *testing.T)   { testArticleReachStore(t, NewMemoryStore()) }
func TestArticleReachPostgres(t *testing.T) { testArticleReachStore(t, sessionTestStore(t)) }

func testArticleReachStore(t *testing.T, s Store) {
	t.Helper()
	ctx := context.Background()
	p := testPublication()
	p.ID = ""
	p.Slug = "reach-" + randomID()
	if err := s.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	view := ArticleView{PublicationID: p.ID, Nonce: randomUUID(), Kind: "full", At: now}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.RecordArticleView(ctx, view); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	view.Nonce = randomUUID()
	view.Kind = "preview"
	if err := s.RecordArticleView(ctx, view); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateCampaignStats(ctx, p.ID, PublicationStats{Recipients: 100, Sent: 80, Bounced: 5}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.RecordOpen(ctx, OpenEvent{PublicationID: p.ID, RecipientHash: "opaque-message-recipient", TokenHash: "unique-message-" + p.ID, OpenedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() ReachMetrics {
		t.Helper()
		rows, err := s.PublicationReach(ctx, []string{p.ID})
		if err != nil {
			t.Fatal(err)
		}
		return rows[p.ID]
	}
	r := read()
	if r.Stats.WebViews != 1 || r.PreviewViews != 1 || r.Stats.UniqueOpens != 1 || r.Stats.TotalOpens != 2 || r.Stats.Sent != 80 || r.CountedSince == nil || !r.CountedSince.Equal(now) {
		t.Fatalf("bad aggregate: %#v", r)
	}
	if emailOpenRate(r.Stats) != "1.3%" || emailOpenRate(PublicationStats{}) != "—" {
		t.Fatal("incorrect open rate")
	}
	var claims atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.ClaimXReachRefresh(ctx, p.ID, "123", now)
			if err != nil {
				t.Error(err)
			}
			if ok {
				claims.Add(1)
			}
		}()
	}
	wg.Wait()
	if claims.Load() != 1 {
		t.Fatalf("refresh claims=%d", claims.Load())
	}
	if err := s.SaveXReach(ctx, p.ID, "123", &XReachMetrics{Impressions: 0}, "", now); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.X == nil || got.X.Impressions != 0 {
		t.Fatal("reported zero treated as unavailable")
	}
	if err := s.SaveXReach(ctx, p.ID, "123", nil, "rate_limited", now); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.X == nil || got.XError != "rate_limited" || got.XObservedAt == nil {
		t.Fatal("refresh failure erased last known counts")
	}
	if ok, err := s.ClaimXReachRefresh(ctx, p.ID, "123", now.Add(reachRefreshInterval)); err != nil || !ok {
		t.Fatal("refresh did not become due", err)
	}
	if ok, err := s.ClaimXReachRefresh(ctx, p.ID, "456", now); err != nil || !ok {
		t.Fatal("replacement post retained old cache", err)
	}
	if err := s.SaveXReach(ctx, p.ID, "123", &XReachMetrics{Impressions: 999}, "", now); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.X != nil || got.XPostID != "456" {
		t.Fatal("old request overwrote replacement post")
	}
	if err := s.PruneArticleViewReceipts(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Stats.WebViews != 1 || got.PreviewViews != 1 {
		t.Fatal("receipt pruning changed totals")
	}
	daily, err := s.DailyReach(ctx, []string{p.ID}, reachDayStart(now), reachDayStart(now).AddDate(0, 0, 1))
	if err != nil || len(daily) != 1 || daily[0].FullViews != 1 || daily[0].PreviewViews != 1 || daily[0].EmailOpens != 2 {
		t.Fatal("daily counters lost events or counted duplicate beacons", daily, err)
	}
	if pg, ok := s.(*PostgresStore); ok {
		var count int
		if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM insider_article_view_receipts`).Scan(&count); err != nil || count != 0 {
			t.Fatal("expired receipts retained", count, err)
		}
	}
}

func reachTestServer(p ...*Publication) *Server {
	return NewServer(ServerConfig{BaseURL: "https://insider.test", TrackingSecret: []byte("reach-test-secret")}, NewMemoryStore(p...), log.New(io.Discard, "", 0))
}

func reachSession(t *testing.T, s *Server, u *User) []*http.Cookie {
	t.Helper()
	w := httptest.NewRecorder()
	if err := s.sessions.CreateContext(context.Background(), w, u); err != nil {
		t.Fatal(err)
	}
	return w.Result().Cookies()
}

func reachGet(s *Server, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "https://insider.test"+path, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, r)
	return w
}

func TestArticleViewBeaconPrivacyAndIntegrity(t *testing.T) {
	p := testPublication()
	p.Kind = KindArticle
	p.Access = AccessPublic
	s := reachTestServer(p)
	response := reachGet(s, "/p/"+p.Slug, nil)
	token := html.UnescapeString(between(response.Body.String(), `data-reach-token="`, `"`))
	if token == "" || !strings.Contains(response.Body.String(), `data-reach-kind="full"`) {
		t.Fatal("no public view token")
	}
	post := func(token, kind, origin string, headers map[string]string) *httptest.ResponseRecorder {
		data, _ := json.Marshal(map[string]string{"Token": token, "Kind": kind})
		r := httptest.NewRequest("POST", "https://insider.test/events/article-view", strings.NewReader(string(data)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		for key, value := range headers {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		if len(w.Result().Cookies()) != 0 {
			t.Fatal("view beacon issued a cookie")
		}
		return w
	}
	for range 2 {
		if w := post(token, "full", "https://insider.test", nil); w.Code != 204 {
			t.Fatalf("count status=%d", w.Code)
		}
	}
	if w := post(token, "preview", "https://insider.test", nil); w.Code != 400 {
		t.Fatal("token switched kind")
	}
	if w := post(token, "full", "https://foreign.test", nil); w.Code != 403 {
		t.Fatal("cross-origin beacon accepted")
	}
	if w := post(token+"tampered", "full", "https://insider.test", nil); w.Code != 400 {
		t.Fatal("tampered token accepted")
	}
	expired := signedSubscriberLink(s.config.TrackingSecret, "reach:full", randomUUID(), p.ID, time.Now().Add(-time.Second))
	if w := post(expired, "full", "https://insider.test", nil); w.Code != 400 {
		t.Fatal("expired token accepted")
	}
	for _, headers := range []map[string]string{{"DNT": "1"}, {"Sec-GPC": "1"}, {"User-Agent": "ExampleBot"}} {
		fresh := signedSubscriberLink(s.config.TrackingSecret, "reach:full", randomUUID(), p.ID, time.Now().Add(time.Minute))
		if w := post(fresh, "full", "https://insider.test", headers); w.Code != 204 {
			t.Fatal("privacy opt-out failed")
		}
		r := httptest.NewRequest("GET", "https://insider.test/p/"+p.Slug, nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		if strings.Contains(w.Body.String(), "data-reach-token") {
			t.Fatal("privacy request received tracking token")
		}
	}
	stats, _ := s.store.Stats(context.Background(), p.ID)
	if stats.WebViews != 1 {
		t.Fatal("duplicate or excluded view counted", stats.WebViews)
	}
	editor := &User{Author: Author{PersonID: "editor"}, Roles: []string{"insider-editor"}}
	if strings.Contains(reachGet(s, "/p/"+p.Slug, reachSession(t, s, editor)).Body.String(), "data-reach-token") {
		t.Fatal("editorial page view tracked")
	}
	private := clonePublication(p)
	private.ID = "private"
	private.Slug = "private-story"
	private.Access = AccessMembers
	if err := s.store.Save(context.Background(), private); err != nil {
		t.Fatal(err)
	}
	w := reachGet(s, "/p/"+private.Slug, nil)
	if !strings.Contains(w.Body.String(), `data-reach-kind="preview"`) {
		t.Fatal("paywall was counted as full access")
	}
}

func TestReachReportAuthorizationAndRendering(t *testing.T) {
	p := testPublication()
	p.Authors = []Author{{PersonID: "author", Name: "Writer"}}
	p.Contributors = []Author{{PersonID: "contributor", Name: "Contributor"}}
	other := clonePublication(p)
	other.ID = "other"
	other.Slug = "other"
	other.Title = "Unrelated secret title"
	other.Authors = []Author{{PersonID: "someone-else", Name: "Other"}}
	other.Contributors = nil
	draft := clonePublication(p)
	draft.ID = "draft"
	draft.Title = "Unpublished secret title"
	draft.Status = StatusDraft
	s := reachTestServer(p, other, draft)
	if err := s.store.RecordArticleView(context.Background(), ArticleView{PublicationID: p.ID, Nonce: randomUUID(), Kind: "full", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, role string
		all      bool
	}{{"author", "insider-reporter", false}, {"contributor", "insider-contributor", false}, {"editor", "insider-editor", true}} {
		cookies := reachSession(t, s, &User{Author: Author{PersonID: tc.id, Name: tc.id}, Roles: []string{tc.role}})
		w := reachGet(s, "/studio/reach", cookies)
		if w.Code != 200 || !strings.Contains(w.Body.String(), p.Title) || strings.Contains(w.Body.String(), draft.Title) || !strings.Contains(w.Body.String(), "What these numbers mean") {
			t.Fatalf("report incomplete for %s: %d %s", tc.id, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), other.Title) != tc.all {
			t.Fatal("report scope mismatch", tc.id)
		}
		w = reachGet(s, "/studio/articles/"+other.ID+"/reach", cookies)
		if !tc.all && w.Code != 404 {
			t.Fatal("guessed ID exposed other author's reach", tc.id)
		}
		w = reachGet(s, "/studio/articles/"+p.ID+"/reach", cookies)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Views unavailable") || !strings.Contains(w.Body.String(), "No published X post") {
			t.Fatal("missing detail or unavailable state", w.Body.String())
		}
	}
	if w := reachGet(s, "/studio/reach", nil); w.Code != 303 {
		t.Fatal("anonymous report access", w.Code)
	}
	cookies := reachSession(t, s, &User{Author: Author{PersonID: "reader"}})
	if w := reachGet(s, "/studio/reach", cookies); w.Code != 403 {
		t.Fatal("reader report access", w.Code)
	}
}

type reachRoundTripper func(*http.Request) (*http.Response, error)

func (f reachRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestXReachUsesPublishedPostAndPreservesUnavailableCounts(t *testing.T) {
	s := reachTestServer()
	s.config.XUserAccessToken = "fixture-token"
	for _, tc := range []struct {
		name, body string
		status     int
		problem    string
	}{
		{"valid", `{"data":{"id":"123","public_metrics":{"impression_count":1234,"like_count":8}}}`, 200, ""},
		{"zero", `{"data":{"id":"123","public_metrics":{"impression_count":0}}}`, 200, ""},
		{"omitted", `{"data":{"id":"123","public_metrics":{"like_count":8}}}`, 200, "missing_metrics"},
		{"wrong post", `{"data":{"id":"456","public_metrics":{"impression_count":10}}}`, 200, "unavailable"},
		{"negative", `{"data":{"id":"123","public_metrics":{"impression_count":-1}}}`, 200, "unavailable"},
		{"permissions", `private provider error`, 403, "permission_denied"},
		{"limited", `private provider error`, 429, "rate_limited"},
		{"redirect", ``, 302, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.httpClient = &http.Client{Transport: reachRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.URL.String() != "https://api.x.com/2/tweets/123?tweet.fields=public_metrics" || r.Header.Get("Authorization") != "Bearer fixture-token" {
					t.Errorf("incorrect metrics request: %s", r.URL)
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": []string{"https://wrong.test"}}, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			m, problem := s.fetchXReach(context.Background(), "123")
			if problem != tc.problem || (m == nil) != (tc.problem != "") {
				t.Fatalf("metrics=%#v problem=%s", m, problem)
			}
		})
	}
}

func TestXReachRefreshRequiresAssignmentCSRFAndCooldown(t *testing.T) {
	p := testPublication()
	p.Authors = []Author{{PersonID: "author", Name: "Writer"}}
	s := reachTestServer(p)
	s.config.XUserAccessToken = "fixture-token"
	s.store.ReplaceDeliveries(context.Background(), p.ID, []*Delivery{{PublicationID: p.ID, Destination: DestinationX, Status: DeliveryPublished, ExternalID: "123"}})
	var calls atomic.Int32
	s.httpClient = &http.Client{Transport: reachRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":{"id":"123","public_metrics":{"impression_count":12}}}`))}, nil
	})}
	cookies := reachSession(t, s, &User{Author: p.Authors[0], Roles: []string{"insider-reporter"}})
	page := reachGet(s, "/studio/articles/"+p.ID+"/reach", cookies)
	csrf := html.UnescapeString(between(page.Body.String(), `name="csrf" value="`, `"`))
	post := func(csrf string, cookies []*http.Cookie) int {
		values := url.Values{"csrf": {csrf}}
		r := httptest.NewRequest("POST", "https://insider.test/studio/articles/"+p.ID+"/reach/x", strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		return w.Code
	}
	if code := post("bad", cookies); code != 403 {
		t.Fatal("CSRF bypass", code)
	}
	for range 2 {
		if code := post(csrf, cookies); code != 303 {
			t.Fatal("refresh failed", code)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("refresh not throttled", calls.Load())
	}
	if w := reachGet(s, "/studio/articles/"+p.ID+"/reach", cookies); !strings.Contains(w.Body.String(), "Last reported:") || !strings.Contains(w.Body.String(), "12") {
		t.Fatal("metrics did not render", w.Body.String())
	}
	other := reachSession(t, s, &User{Author: Author{PersonID: "other"}, Roles: []string{"insider-reporter"}})
	otherPage := reachGet(s, "/studio/reach", other)
	otherCSRF := html.UnescapeString(between(otherPage.Body.String(), `name="csrf" value="`, `"`))
	if code := post(otherCSRF, other); code != 404 {
		t.Fatal("unassigned author could refresh", code)
	}
	if calls.Load() != 1 {
		t.Fatal("unauthorized API request")
	}
}
