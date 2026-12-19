package insider

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type readerCheckoutPage struct {
	Article                                                 *Publication
	ReturnTo, Action, Term, RequestID, StatusURL, RestartID string
	Recurring, Card, Lightning, Waiting                     bool
	NeedsSignIn                                             bool
	SignupProvider, SignupQuoteExpires                      string
	ArticlePriceCents                                       int64
}

type readerCheckoutStatus struct {
	RequestID      string    `json:"request_id"`
	ProductCode    string    `json:"product_code"`
	ResourceID     string    `json:"resource_id,omitempty"`
	Status         string    `json:"status"`
	AmountCents    int64     `json:"amount_cents"`
	AmountSats     int64     `json:"amount_sats,omitempty"`
	PaymentRequest string    `json:"payment_request,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
	QRPNG          string    `json:"qr_png,omitempty"`
	Ready          bool      `json:"ready"`
	ReturnTo       string    `json:"return_to,omitempty"`
	Description    string    `json:"description,omitempty"`
	RestartURL     string    `json:"restart_url,omitempty"`
}

// Checkout returns only to an article or the account page, never another
// checkout, login endpoint, or a user-supplied external origin.
func checkoutReturn(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "" && u.Host == "" && u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" &&
		(u.Path == "/account" || (strings.HasPrefix(u.Path, "/p/") && len(strings.TrimPrefix(u.Path, "/p/")) > 0 && u.Path != "/p/." && u.Path != "/p/.." && !strings.ContainsAny(strings.TrimPrefix(u.Path, "/p/"), "/\\"))) {
		return u.Path
	}
	return "/account"
}

func (s *Server) checkoutUser(w http.ResponseWriter, r *http.Request) *User {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	u, _ := s.sessions.Current(r)
	if u == nil || u.PersonID == "" {
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return nil
	}
	return u
}

func (s *Server) readerCheckout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.rejectClosedPurchase(w, r) {
		return
	}
	u, _ := s.sessions.Current(r)
	q := r.URL.Query()
	var signup *CheckoutSignup
	if q.Get("verified_signup") != "" {
		var err error
		signup, err = s.checkoutSignupForUser(r, u)
		if err != nil {
			if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrAccountDeleted) {
				s.internalError(w, err)
				return
			}
			s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: "This checkout link has expired. Return to checkout to continue."}, 410)
			return
		}
		current, err := s.checkoutSignupOffer(r, signup.offerValues())
		if err != nil || current.AmountCents != signup.AmountCents || current.Recurring != signup.Recurring {
			s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: "This offer has changed. Review checkout before continuing.", BackURL: signup.checkoutURL()}, 409)
			return
		}
		q = signup.offerValues()
	}
	p := &readerCheckoutPage{ReturnTo: checkoutReturn(q.Get("return_to")), Action: "/account/membership/checkout", Term: "annual"}
	p.NeedsSignIn = u == nil || u.PersonID == ""
	if signup != nil {
		p.SignupProvider, p.RequestID = signup.Provider, signup.RequestID
		p.SignupQuoteExpires = signup.ConsumedAt.Add(commerceQuoteTTL).UTC().Format(time.RFC3339)
	}
	if id := q.Get("restart"); validTipID(id) {
		p.RestartID = id
	}
	if q.Get("term") == "monthly" {
		p.Term = "monthly"
	}
	configured := s.config.DemoMode || (s.config.CommerceCheckoutEndpoint != "" && s.config.CommerceToken != "")
	p.Lightning = configured && !s.config.LegacyCheckoutDisabled
	p.Recurring = s.recurringMembershipAvailable()
	p.Card = p.Lightning || p.Recurring
	if slug := q.Get("article"); slug != "" {
		article, err := s.store.GetBySlug(r.Context(), slug)
		if err != nil || article == nil || article.Status != StatusPublished || article.EffectiveAccess(time.Now()) != AccessMembers {
			http.NotFound(w, r)
			return
		}
		p.Article, p.ReturnTo, p.Action = article, "/p/"+article.Slug, "/p/"+article.Slug+"/purchase"
		p.ArticlePriceCents = DefaultArticleUnlockCents
		campaign, err := s.store.OpenAccessCampaign(r.Context(), article.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			s.internalError(w, err)
			return
		}
		if campaign != nil && campaign.State == OpenAccessFunding {
			p.ArticlePriceCents = campaign.ArticlePriceCents
		}
		p.Card, p.Recurring = p.Lightning, false
		if !p.NeedsSignIn {
			ready, err := s.store.HasPaidAccess(r.Context(), u.PersonID, article.ID, time.Now())
			if err != nil {
				s.internalError(w, err)
				return
			}
			if ready {
				http.Redirect(w, r, p.ReturnTo, 303)
				return
			}
		}
	} else if !p.NeedsSignIn {
		ready, err := s.store.HasMembershipAccess(r.Context(), u.PersonID, time.Now())
		if err != nil {
			s.internalError(w, err)
			return
		}
		if ready {
			http.Redirect(w, r, p.ReturnTo, 303)
			return
		}
		billing, message := s.loadAccountBilling(r.Context(), u.PersonID)
		if billing != nil || message != "" {
			http.Redirect(w, r, "/account", 303)
			return
		}
	}
	s.render(w, r, "checkout.tmpl", pageData{Title: "Checkout · bitcoin++ Insider", BodyClass: "checkout-page", User: u, ReaderCheckout: p})
}

// The no-JavaScript path preserves the offer without turning a GET or an OAuth
// callback into a payment instruction. The reader confirms payment after login.
func (s *Server) checkoutSignIn(w http.ResponseWriter, r *http.Request) {
	q := url.Values{"return_to": {checkoutReturn(r.URL.Query().Get("return_to"))}}
	if slug := r.URL.Query().Get("article"); slug != "" {
		p, err := s.store.GetBySlug(r.Context(), slug)
		if err != nil || p.Status != StatusPublished || p.EffectiveAccess(time.Now()) != AccessMembers {
			http.NotFound(w, r)
			return
		}
		q.Set("article", p.Slug)
	} else {
		term := r.URL.Query().Get("term")
		if term != "monthly" && term != "annual" {
			http.Error(w, "Choose a membership term.", http.StatusBadRequest)
			return
		}
		q.Set("term", term)
	}
	provider := r.URL.Query().Get("payment_provider")
	if provider != "stripe" && provider != "opennode" {
		http.Error(w, "Choose a payment method.", http.StatusBadRequest)
		return
	}
	q.Set("payment_provider", provider)
	http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape("/checkout?"+q.Encode()), http.StatusSeeOther)
}

func (s *Server) readerPayment(w http.ResponseWriter, r *http.Request) {
	u := s.checkoutUser(w, r)
	if u == nil {
		return
	}
	id := r.PathValue("request")
	if !validTipID(id) {
		http.NotFound(w, r)
		return
	}
	p := &readerCheckoutPage{Waiting: true, RequestID: id, ReturnTo: checkoutReturn(r.URL.Query().Get("return_to")), StatusURL: "/checkout/pay/" + url.PathEscape(id) + "/status?return_to=" + url.QueryEscape(checkoutReturn(r.URL.Query().Get("return_to")))}
	s.render(w, r, "checkout.tmpl", pageData{Title: "Complete your payment · Insider", BodyClass: "checkout-page", User: u, ReaderCheckout: p})
}

func (s *Server) readCommerceCheckout(r *http.Request, person, id string) (*readerCheckoutStatus, error) {
	endpoint, err := url.Parse(s.config.CommerceCheckoutEndpoint)
	if err != nil || endpoint.Host == "" || s.config.CommerceToken == "" {
		return nil, errors.New("checkout unavailable")
	}
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") + "/" + id
	endpoint.RawPath, endpoint.Fragment = "", ""
	q := url.Values{"person_id": {person}}
	endpoint.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.config.CommerceToken)
	client := *s.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 {
		return nil, ErrNotFound
	}
	if resp.StatusCode != 200 {
		return nil, errors.New("checkout status unavailable")
	}
	var status readerCheckoutStatus
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	if err = decoder.Decode(&status); err != nil {
		return nil, err
	}
	if err = ensureJSONEnd(decoder); err != nil {
		return nil, err
	}
	if status.RequestID != id {
		return nil, errors.New("checkout mismatch")
	}
	// Neither commerce response fields nor browser redirects grant access.
	status.Ready = false
	status.ReturnTo = ""
	return &status, nil
}

func (s *Server) readerPaymentStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	u, _ := s.sessions.Current(r)
	if u == nil || u.PersonID == "" {
		writeJSONError(w, "Sign in again to check your payment.", 401)
		return
	}
	id := r.PathValue("request")
	if !validTipID(id) {
		http.NotFound(w, r)
		return
	}
	status, err := s.readCommerceCheckout(r, u.PersonID, id)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		writeJSONError(w, "Checking your payment. Please try again.", 503)
		return
	}
	status.ReturnTo = checkoutReturn(r.URL.Query().Get("return_to"))
	switch status.ProductCode {
	case openAccessArticleProduct:
		p, lookupErr := s.store.GetByID(r.Context(), status.ResourceID)
		if lookupErr != nil {
			http.NotFound(w, r)
			return
		}
		status.ReturnTo = "/p/" + p.Slug
		status.Description = p.Title
		status.RestartURL = "/checkout?article=" + url.QueryEscape(p.Slug) + "&restart=" + url.QueryEscape(id)
		status.Ready, err = s.store.HasPaidAccess(r.Context(), u.PersonID, p.ID, time.Now())
	case openAccessAnnualProduct, monthlyMembershipProduct:
		term := "annual"
		status.Description = "One year of Insider"
		if status.ProductCode == monthlyMembershipProduct {
			term = "monthly"
			status.Description = "One month of Insider"
		}
		status.RestartURL = "/checkout?term=" + term + "&return_to=" + url.QueryEscape(status.ReturnTo) + "&restart=" + url.QueryEscape(id)
		status.Ready, err = s.store.HasMembershipAccess(r.Context(), u.PersonID, time.Now())
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	closure, err := s.store.ServiceClosure(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	if closureEffective(closure, time.Now()) {
		status.Ready = false
		status.RestartURL = ""
		status.Status = "closed"
	}
	if status.Status != "pending" || !status.ExpiresAt.After(time.Now()) || !validPaymentRequest(status.PaymentRequest) {
		status.PaymentRequest, status.QRPNG = "", ""
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func (s *Server) checkoutComplete(w http.ResponseWriter, r *http.Request) {
	u := s.checkoutUser(w, r)
	if u == nil {
		return
	}
	returnTo := checkoutReturn(r.URL.Query().Get("return_to"))
	p := &readerCheckoutPage{Waiting: true, ReturnTo: returnTo, StatusURL: "/checkout/access?return_to=" + url.QueryEscape(returnTo) + "&article=" + url.QueryEscape(r.URL.Query().Get("article"))}
	s.render(w, r, "checkout.tmpl", pageData{Title: "Confirming your access · Insider", BodyClass: "checkout-page", User: u, ReaderCheckout: p})
}

func (s *Server) checkoutAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	u, _ := s.sessions.Current(r)
	if u == nil || u.PersonID == "" {
		writeJSONError(w, "Sign in again to check your access.", 401)
		return
	}
	status := readerCheckoutStatus{Status: "confirming", ReturnTo: checkoutReturn(r.URL.Query().Get("return_to"))}
	var err error
	if slug := r.URL.Query().Get("article"); slug != "" {
		p, e := s.store.GetBySlug(r.Context(), slug)
		if e != nil || p.Status != StatusPublished {
			http.NotFound(w, r)
			return
		}
		status.Ready, err = s.store.HasPaidAccess(r.Context(), u.PersonID, p.ID, time.Now())
		status.ReturnTo = "/p/" + p.Slug
	} else {
		status.Ready, err = s.store.HasMembershipAccess(r.Context(), u.PersonID, time.Now())
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	closure, err := s.store.ServiceClosure(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	if closureEffective(closure, time.Now()) {
		status.Ready = false
		status.Status = "closed"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func checkoutCompletionURL(base, returnTo, article string) string {
	q := url.Values{"return_to": {checkoutReturn(returnTo)}}
	if article != "" {
		q.Set("article", article)
	}
	return strings.TrimRight(base, "/") + "/checkout/complete?" + q.Encode()
}

func (s *Server) finishReaderCheckout(w http.ResponseWriter, r *http.Request, request, provider, returnTo string) bool {
	// Without JavaScript retain the provider's hosted checkout as a fallback.
	if r.FormValue("checkout_flow") != "focused" || !strings.Contains(r.Header.Get("Accept"), "application/json") {
		return false
	}
	if provider == "opennode" {
		redirectCheckout(w, r, "/checkout/pay/"+url.PathEscape(request)+"?return_to="+url.QueryEscape(checkoutReturn(returnTo)))
		return true
	}
	return false
}

func redirectCheckout(w http.ResponseWriter, r *http.Request, target string) {
	if r.FormValue("checkout_flow") == "focused" && strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "private, no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"checkout_url": target})
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
