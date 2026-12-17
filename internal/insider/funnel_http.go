package insider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const funnelCookieName = "insider_funnel"

type funnelPage struct {
	Rows         []FunnelCount
	Filter       FunnelFilter
	Days         string
	Publications []*Publication
}

func (s *Server) funnelEnabled(r *http.Request) bool {
	ua := strings.ToLower(r.UserAgent())
	return len(s.config.TrackingSecret) > 0 && r.Header.Get("DNT") != "1" && r.Header.Get("Sec-GPC") != "1" &&
		!strings.Contains(ua, "bot") && !strings.Contains(ua, "crawler") && !strings.Contains(ua, "spider")
}
func (s *Server) funnelJourney(w http.ResponseWriter, r *http.Request, create bool) *FunnelEvent {
	if !s.funnelEnabled(r) {
		return nil
	}
	if c, err := r.Cookie(funnelCookieName); err == nil {
		id, segment, ok := parseSignedSubscriberLink(s.config.TrackingSecret, c.Value, "funnel-journey", time.Now())
		parts := strings.Split(segment, ":")
		if ok && lifecycleUUID.MatchString(id) && len(parts) == 2 && (parts[0] == "anonymous" || parts[0] == "signed_in") && (parts[1] == "mobile" || parts[1] == "desktop") {
			return &FunnelEvent{JourneyID: id, Audience: parts[0], Device: parts[1], CreatedAt: time.Now().UTC()}
		}
	}
	if !create || w == nil {
		return nil
	}
	e := &FunnelEvent{JourneyID: randomUUID(), Audience: "anonymous", Device: "desktop", CreatedAt: time.Now().UTC()}
	if u, _ := s.sessions.Current(r); u != nil {
		e.Audience = "signed_in"
	}
	ua := strings.ToLower(r.UserAgent())
	if strings.Contains(ua, "mobile") || strings.Contains(ua, "android") {
		e.Device = "mobile"
	}
	value := signedSubscriberLink(s.config.TrackingSecret, "funnel-journey", e.JourneyID, e.Audience+":"+e.Device, time.Now().Add(24*time.Hour))
	cookie := &http.Cookie{Name: funnelCookieName, Value: value, Path: "/", HttpOnly: true, Secure: strings.HasPrefix(s.config.BaseURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: 86400}
	http.SetCookie(w, cookie)
	// Replace an expired/invalid cookie in this request as well as the browser,
	// so page tokens and subsequent hooks see the newly issued journey.
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, old := range cookies {
		if old.Name != funnelCookieName {
			r.AddCookie(old)
		}
	}
	r.AddCookie(cookie)
	return e
}
func (s *Server) funnelArticle(r *http.Request, path string) string {
	u, err := url.Parse(path)
	if err != nil {
		return ""
	}
	slug := ""
	if strings.HasPrefix(u.Path, "/p/") {
		slug = strings.TrimPrefix(u.Path, "/p/")
	}
	if u.Path == "/checkout" {
		slug = u.Query().Get("article")
		if slug == "" {
			slug = strings.TrimPrefix(checkoutReturn(u.Query().Get("return_to")), "/p/")
		}
	}
	p, err := s.store.GetBySlug(r.Context(), slug)
	if err == nil && p.Status == StatusPublished {
		return p.ID
	}
	return ""
}
func (s *Server) funnelPageToken(w http.ResponseWriter, r *http.Request, kind, article string) string {
	e := s.funnelJourney(w, r, true)
	if e == nil {
		return ""
	}
	return signedSubscriberLink(s.config.TrackingSecret, subscriberLinkPurpose("funnel-page:"+kind), e.JourneyID, article, time.Now().Add(30*time.Minute))
}
func (s *Server) recordFunnelAuth(w http.ResponseWriter, r *http.Request, stage, path string) {
	e := s.funnelJourney(w, r, stage == "signin_started")
	if e == nil {
		return
	}
	e.Stage, e.ArticleID = stage, s.funnelArticle(r, path)
	if err := s.store.RecordFunnelEvent(r.Context(), *e); err != nil {
		s.logger.Printf("record sign-in funnel: %v", err)
	}
}
func (s *Server) readerFunnelEvent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// Browser events can describe views and choices, never payment or identity.
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "invalid origin", 403)
		return
	}
	origin, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || origin.Host != r.Host || (origin.Scheme != "https" && origin.Scheme != "http") {
		http.Error(w, "invalid origin", 403)
		return
	}
	e := s.funnelJourney(nil, r, false)
	if e == nil {
		w.WriteHeader(204)
		return
	}
	var in struct{ Token, Kind, Stage, Offer, Provider string }
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || ensureJSONEnd(d) != nil {
		http.Error(w, "invalid event", 400)
		return
	}
	allowed := (in.Kind == "paywall" && (in.Stage == "paywall_view" || in.Stage == "offer_selected")) || (in.Kind == "checkout" && (in.Stage == "checkout_view" || in.Stage == "offer_selected")) || (in.Kind == "article" && in.Stage == "article_opened")
	id, article, valid := parseSignedSubscriberLink(s.config.TrackingSecret, in.Token, subscriberLinkPurpose("funnel-page:"+in.Kind), time.Now())
	if !allowed || !valid || id != e.JourneyID {
		http.Error(w, "invalid event", 400)
		return
	}
	e.ArticleID, e.Stage, e.Offer, e.Provider = article, in.Stage, in.Offer, in.Provider
	if !e.valid() {
		http.Error(w, "invalid event", 400)
		return
	}
	if err := s.store.RecordFunnelEvent(r.Context(), *e); err != nil {
		s.logger.Printf("record reader funnel: %v", err)
		http.Error(w, "temporarily unavailable", 503)
		return
	}
	w.WriteHeader(204)
}
func (s *Server) recordFunnelCheckout(r *http.Request, p openAccessCheckoutRequest, result openAccessCheckoutResponse) {
	e := s.funnelJourney(nil, r, false)
	if e == nil {
		return
	}
	e.Stage, e.Offer, e.Provider = "checkout_started", funnelOffer(p.ProductCode), p.PaymentProvider
	e.ArticleID = p.ResourceID
	if e.ArticleID == "" {
		e.ArticleID = s.funnelArticle(r, r.FormValue("return_to"))
	}
	hash := sha256.Sum256([]byte(p.PersonID + "\x00" + p.RequestID))
	c := FunnelCheckout{FunnelEvent: *e, Key: hex.EncodeToString(hash[:]), PersonID: p.PersonID, OrderID: result.OrderID, CheckoutID: result.CheckoutID}
	if err := s.store.RecordFunnelCheckout(r.Context(), c); err != nil {
		s.logger.Printf("record checkout funnel: %v", err)
	}
}
func (s *Server) recordFunnelPayment(r *http.Request, p openAccessFulfillmentPayload) error {
	if len(s.config.TrackingSecret) == 0 || p.EventKind != OpenAccessSettled || funnelOffer(p.ProductCode) == "" {
		return nil
	}
	return s.store.RecordFunnelPayment(r.Context(), FunnelPayment{EventID: p.EventID, PersonID: p.PersonID, Offer: funnelOffer(p.ProductCode), Provider: p.Provider, OrderID: p.OrderPublicID, CheckoutID: p.CheckoutID, PaidAt: p.OccurredAt, CreatedAt: time.Now().UTC()})
}
func (s *Server) readerFunnelReport(w http.ResponseWriter, r *http.Request) {
	u := s.requireWriter(w, r)
	if u == nil {
		return
	}
	if !u.CanEdit() {
		http.Error(w, "An editor account is required.", 403)
		return
	}
	page := &funnelPage{Days: "30"}
	if r.URL.Query().Get("days") == "7" {
		page.Days = "7"
	}
	duration := 30 * 24 * time.Hour
	if page.Days == "7" {
		duration = 7 * 24 * time.Hour
	}
	page.Filter = FunnelFilter{Since: time.Now().UTC().Add(-duration), ArticleID: r.URL.Query().Get("article"), Audience: r.URL.Query().Get("audience"), Device: r.URL.Query().Get("device"), Offer: r.URL.Query().Get("offer"), Provider: r.URL.Query().Get("provider")}
	var err error
	page.Rows, err = s.store.FunnelCounts(r.Context(), page.Filter)
	if err != nil {
		s.internalError(w, err)
		return
	}
	page.Publications, err = s.store.List(r.Context(), false)
	if err != nil {
		s.internalError(w, err)
		return
	}
	sortedFunnelPublications(page.Publications)
	s.render(w, r, "funnel.tmpl", pageData{Title: "Reader conversion · Insider", User: u, Funnel: page})
}
func (s *Server) runFunnelCleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := s.store.PruneFunnel(ctx, time.Now().UTC().Add(-30*24*time.Hour)); err != nil && ctx.Err() == nil {
			s.logger.Printf("prune reader funnel: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
