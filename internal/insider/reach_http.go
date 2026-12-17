package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type reachRow struct {
	Publication *Publication
	Metrics     ReachMetrics
	OpenRate    string
}

type reachPage struct {
	Rows         []reachRow
	People       []Author
	PersonID     string
	Query        string
	Detail       *Publication
	Totals       PublicationStats
	PreviewViews int64
	OpenRate     string
	XImpressions int64
	XAvailable   int
	XPostID      string
	XCanRefresh  bool
	Chart        reachChart
}

func (s *Server) reachPageToken(r *http.Request, data pageData) (string, string) {
	p := data.Publication
	if !s.funnelEnabled(r) || p == nil || p.Status != StatusPublished || p.Kind == KindDigest || data.User.CanWrite() {
		return "", ""
	}
	kind := "full"
	if data.ArticlePreview {
		kind = "preview"
	}
	return signedSubscriberLink(s.config.TrackingSecret, subscriberLinkPurpose("reach:"+kind), randomUUID(), p.ID, time.Now().Add(10*time.Minute)), kind
}

func (s *Server) recordArticleView(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.funnelEnabled(r) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.Host != r.Host || (origin.Scheme != "https" && origin.Scheme != "http") || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "invalid origin", 403)
		return
	}
	var in struct{ Token, Kind string }
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || ensureJSONEnd(d) != nil || (in.Kind != "full" && in.Kind != "preview") {
		http.Error(w, "invalid view", 400)
		return
	}
	now := time.Now().UTC()
	nonce, id, ok := parseSignedSubscriberLink(s.config.TrackingSecret, in.Token, subscriberLinkPurpose("reach:"+in.Kind), now)
	if !ok || !validUUID(nonce) {
		http.Error(w, "invalid view", 400)
		return
	}
	if err := s.store.RecordArticleView(r.Context(), ArticleView{PublicationID: id, Nonce: nonce, Kind: in.Kind, At: now}); err != nil {
		s.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) reachReport(w http.ResponseWriter, r *http.Request) {
	u := s.requireWriter(w, r)
	if u == nil {
		return
	}
	items, err := s.store.List(r.Context(), false)
	if err != nil {
		s.internalError(w, err)
		return
	}
	page := &reachPage{PersonID: r.URL.Query().Get("author"), Query: strings.TrimSpace(r.URL.Query().Get("q"))}
	var visible []*Publication
	var ids []string
	people := map[string]Author{}
	for _, p := range items {
		if !u.CanViewReach(p) {
			continue
		}
		if r.PathValue("id") != "" && p.ID != r.PathValue("id") {
			continue
		}
		for _, a := range append(append([]Author{}, p.Authors...), p.Contributors...) {
			if a.PersonID != "" {
				people[a.PersonID] = a
			}
		}
		if page.PersonID != "" {
			found := false
			for _, a := range append(append([]Author{}, p.Authors...), p.Contributors...) {
				if a.PersonID == page.PersonID {
					found = true
				}
			}
			if !found {
				continue
			}
		}
		if page.Query != "" && !strings.Contains(strings.ToLower(p.Title), strings.ToLower(page.Query)) {
			continue
		}
		visible = append(visible, p)
		ids = append(ids, p.ID)
	}
	if r.PathValue("id") != "" {
		if len(visible) != 1 {
			http.NotFound(w, r)
			return
		}
		page.Detail = visible[0]
	}
	for _, a := range people {
		page.People = append(page.People, a)
	}
	sort.Slice(page.People, func(i, j int) bool {
		return strings.ToLower(page.People[i].Name) < strings.ToLower(page.People[j].Name)
	})
	metrics, err := s.store.PublicationReach(r.Context(), ids)
	if err != nil {
		s.internalError(w, err)
		return
	}
	start, end := reachWindow(r, time.Now())
	daily, err := s.store.DailyReach(r.Context(), ids, start, end)
	if err != nil {
		s.internalError(w, err)
		return
	}
	page.Chart = makeReachChart(r, daily)
	for _, p := range visible {
		m := metrics[p.ID]
		page.Rows = append(page.Rows, reachRow{Publication: p, Metrics: m, OpenRate: emailOpenRate(m.Stats)})
		page.Totals.WebViews += m.Stats.WebViews
		page.Totals.UniqueOpens += m.Stats.UniqueOpens
		page.Totals.TotalOpens += m.Stats.TotalOpens
		page.Totals.Sent += m.Stats.Sent
		page.Totals.Bounced += m.Stats.Bounced
		page.PreviewViews += m.PreviewViews
		if m.X != nil {
			page.XAvailable++
			page.XImpressions += m.X.Impressions
		}
	}
	page.OpenRate = emailOpenRate(page.Totals)
	if page.Detail != nil {
		deliveries, err := s.store.Deliveries(r.Context(), page.Detail.ID)
		if err != nil {
			s.internalError(w, err)
			return
		}
		page.XPostID = publishedXPostID(deliveries)
		m := metrics[page.Detail.ID]
		page.XCanRefresh = page.XPostID != "" && (m.XPostID != page.XPostID || m.XAttemptedAt == nil || time.Now().After(m.XAttemptedAt.Add(reachRefreshInterval)))
	}
	s.render(w, r, "reach.tmpl", pageData{Title: "Reach · Insider Studio", Reach: page, User: u, Notice: r.URL.Query().Get("notice")})
}

func publishedXPostID(deliveries []*Delivery) string {
	for _, d := range deliveries {
		if d.Destination == DestinationX && d.Status == DeliveryPublished && xPostID.MatchString(d.ExternalID) {
			return d.ExternalID
		}
	}
	return ""
}

func (s *Server) refreshXReach(w http.ResponseWriter, r *http.Request) {
	u := s.requireWriter(w, r)
	if u == nil {
		return
	}
	if !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 403)
		return
	}
	p, err := s.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil || p.Status != StatusPublished || !u.CanViewReach(p) {
		http.NotFound(w, r)
		return
	}
	deliveries, err := s.store.Deliveries(r.Context(), p.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	postID := publishedXPostID(deliveries)
	if postID == "" {
		http.Error(w, "No published X post is linked to this story.", 409)
		return
	}
	claimed, err := s.store.ClaimXReachRefresh(r.Context(), p.ID, postID, time.Now().UTC())
	if err != nil {
		s.internalError(w, err)
		return
	}
	notice := "X counts were checked recently. Refresh is available once an hour."
	if claimed {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		metrics, problem := s.fetchXReach(ctx, postID)
		if err := s.store.SaveXReach(r.Context(), p.ID, postID, metrics, problem, time.Now().UTC()); err != nil {
			s.internalError(w, err)
			return
		}
		notice = "X counts updated."
		if problem != "" {
			notice = "X counts could not be updated. Any previously reported counts are still shown."
		}
	}
	http.Redirect(w, r, "/studio/articles/"+p.ID+"/reach?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

func (s *Server) runReachCleanup(ctx context.Context) {
	clean := func() {
		if err := s.store.PruneArticleViewReceipts(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
			s.logger.Printf("prune anonymous view receipts: %v", err)
		}
	}
	clean()
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			clean()
		}
	}
}
