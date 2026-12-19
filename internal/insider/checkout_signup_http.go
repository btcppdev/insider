package insider

import (
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

type checkoutSignupPage struct {
	Email, Token, Proof, Error, DemoConfirmURL, BackURL, Description string
	AmountCents                                                      int64
	Confirm, Recurring, ExistingAccount                              bool
}

func (signup *CheckoutSignup) offerValues() url.Values {
	q := url.Values{"return_to": {signup.ReturnTo}, "payment_provider": {signup.Provider}}
	if signup.ArticleSlug != "" {
		q.Set("article", signup.ArticleSlug)
	} else {
		q.Set("term", signup.Term)
	}
	return q
}

func (s *Server) checkoutSignupOffer(r *http.Request, values url.Values) (*CheckoutSignup, error) {
	signup := &CheckoutSignup{ReturnTo: checkoutReturn(values.Get("return_to")), Provider: values.Get("payment_provider"), Term: values.Get("term"), ArticleSlug: values.Get("article")}
	configured := s.config.DemoMode || (s.config.CommerceCheckoutEndpoint != "" && s.config.CommerceToken != "")
	legacy := configured && !s.config.LegacyCheckoutDisabled
	if signup.Provider != "stripe" && signup.Provider != "opennode" {
		return nil, errors.New("Choose a payment method.")
	}
	if signup.ArticleSlug != "" {
		p, err := s.store.GetBySlug(r.Context(), signup.ArticleSlug)
		if err != nil || p == nil || p.Status != StatusPublished || p.EffectiveAccess(time.Now()) != AccessMembers {
			return nil, errors.New("This article is no longer available to purchase.")
		}
		signup.Term, signup.ReturnTo, signup.AmountCents = "", "/p/"+p.Slug, DefaultArticleUnlockCents
		campaign, err := s.store.OpenAccessCampaign(r.Context(), p.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, errors.New("We couldn’t load this offer. Please try again.")
		}
		if campaign != nil && campaign.State == OpenAccessFunding {
			signup.AmountCents = campaign.ArticlePriceCents
		}
	} else {
		switch signup.Term {
		case "monthly":
			signup.AmountCents = MonthlyMembershipCents
		case "annual":
			signup.AmountCents = AnnualMembershipCents
		default:
			return nil, errors.New("Choose a monthly or yearly membership.")
		}
		signup.Recurring = signup.Provider == "stripe" && s.recurringMembershipAvailable()
	}
	if !legacy && !signup.Recurring {
		return nil, errors.New("This payment method is temporarily unavailable.")
	}
	return signup, nil
}

func (s *Server) renderCheckoutSignup(w http.ResponseWriter, r *http.Request, page checkoutSignupPage, status int) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if page.BackURL == "" {
		page.BackURL = "/checkout"
	}
	w.WriteHeader(status)
	s.render(w, r, "checkout_signup.tmpl", pageData{Title: "Continue to checkout · Insider", BodyClass: "checkout-page", ReaderCheckout: &readerCheckoutPage{}, CheckoutSignup: &page})
}

func (s *Server) requestCheckoutSignup(w http.ResponseWriter, r *http.Request) {
	if s.rejectClosedPurchase(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid checkout request.", 400)
		return
	}
	signup, err := s.checkoutSignupOffer(r, r.PostForm)
	if err != nil {
		s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: err.Error()}, 400)
		return
	}
	page := checkoutSignupPage{BackURL: signup.checkoutURL()}
	address, err := mail.ParseAddress(strings.TrimSpace(r.PostForm.Get("email")))
	if err != nil || normalizeEmail(address.Address) == "" {
		page.Error = "Enter your email address to continue."
		s.renderCheckoutSignup(w, r, page, 400)
		return
	}
	if signup.Recurring && r.PostForm.Get("renewal_consent") != "yes" {
		page.Error = "Review the renewal terms before continuing."
		s.renderCheckoutSignup(w, r, page, 400)
		return
	}
	if s.directory == nil && !s.config.DemoMode {
		page.Error = "Email signup is temporarily unavailable. Please try again shortly."
		s.renderCheckoutSignup(w, r, page, 503)
		return
	}
	page.Email = normalizeEmail(address.Address)
	subscriber, err := s.store.GetOrCreateSubscriber(r.Context(), page.Email, "")
	if err != nil {
		s.internalError(w, err)
		return
	}
	raw := secureRandom(32)
	signup.TokenHash, _ = subscriberTokenDigest(raw)
	signup.SubscriberID, signup.RequestID = subscriber.ID, randomUUID()
	signup.CreatedAt = time.Now().UTC()
	signup.ExpiresAt = signup.CreatedAt.Add(checkoutSignupLifetime)
	if err = s.store.SaveCheckoutSignup(r.Context(), signup); err != nil {
		if errors.Is(err, errCheckoutSignupThrottled) {
			page.Error = "Check your inbox, or wait a minute before requesting another link."
			s.renderCheckoutSignup(w, r, page, http.StatusTooManyRequests)
			return
		}
		s.internalError(w, err)
		return
	}
	link := strings.TrimRight(s.config.BaseURL, "/") + "/checkout/confirm?token=" + url.QueryEscape(raw)
	message := transactionalEmailRequest{SubscriberID: subscriber.ID, PersonID: subscriber.PersonID, SchemaVersion: 1, Kind: "insider.checkout_confirmation", IdempotencyKey: "insider-checkout-confirmation:" + hex.EncodeToString(signup.TokenHash), Subject: "Continue to your Insider checkout"}
	message.Recipient.Email = subscriber.Email
	message.Text = "Confirm your email to continue to your Insider checkout:\n\n" + link + "\n\n" + signup.description() + " · " + FormatUSD(signup.AmountCents) + " before applicable tax.\nThis link expires in 30 minutes. No payment has been taken."
	message.HTML = `<!doctype html><html><body style="margin:0;background:#080808;color:#f4f0e7;font-family:Arial,sans-serif"><main style="max-width:620px;margin:auto;padding:34px">` + emailBrandHeader(s.config.BaseURL) + `<h1 style="font-size:32px">Continue to checkout.</h1><p style="font-size:18px;line-height:1.6">` + html.EscapeString(signup.description()) + ` · ` + FormatUSD(signup.AmountCents) + ` before applicable tax.</p><p>Confirm your email to create or connect your bitcoin++ account.</p><p><a style="display:inline-block;padding:14px 18px;background:#f4f0e7;color:#080808;font-weight:700;text-decoration:none" href="` + html.EscapeString(link) + `">Continue to checkout →</a></p><p>This link expires in 30 minutes. No payment has been taken.</p></main></body></html>`
	if err = s.enqueueTransactionalEmail(r.Context(), message); err != nil && !(s.config.DemoMode && errors.Is(err, ErrDestinationNotConfigured)) {
		page.Error = "We couldn’t send that link. Please try again shortly."
		s.renderCheckoutSignup(w, r, page, 503)
		return
	}
	if s.config.DemoMode && s.config.MailerEndpoint == "" {
		page.DemoConfirmURL = link
	}
	s.renderCheckoutSignup(w, r, page, 200)
}

func checkoutSignupProofCookie(hash []byte) string {
	return "insider_checkout_" + hex.EncodeToString(hash[:8])
}

// Email-link GETs only show the selected offer. Confirmation requires an
// explicit same-browser POST, so mail scanners cannot sign in or start payment.
func (s *Server) confirmCheckoutSignup(w http.ResponseWriter, r *http.Request) {
	if s.rejectClosedPurchase(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if r.ParseForm() != nil {
		http.Error(w, "Invalid confirmation.", 400)
		return
	}
	raw := r.URL.Query().Get("token")
	if r.Method == http.MethodPost {
		raw = r.PostForm.Get("token")
	}
	hash, ok := subscriberTokenDigest(raw)
	if !ok {
		s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: "This link is invalid or expired. Start checkout again to get a fresh link."}, 410)
		return
	}
	signup, err := s.store.CheckoutSignup(r.Context(), hash, time.Now())
	if err != nil || signup.ConsumedAt != nil {
		if err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrAccountDeleted) {
			s.internalError(w, err)
			return
		}
		s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: "This link has expired or has already been used. Return to checkout to continue."}, 410)
		return
	}
	subscriber, err := s.store.SubscriberByID(r.Context(), signup.SubscriberID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	page := checkoutSignupPage{Email: subscriber.Email, Token: raw, Confirm: true, BackURL: signup.checkoutURL(), Description: signup.description(), AmountCents: signup.AmountCents, Recurring: signup.Recurring, ExistingAccount: subscriber.PersonID != ""}
	cookieName := checkoutSignupProofCookie(hash)
	if r.Method == http.MethodGet {
		page.Proof = secureRandom(32)
		s.sessions.setCookie(w, cookieName, page.Proof, checkoutSignupLifetime)
		s.renderCheckoutSignup(w, r, page, 200)
		return
	}
	proof, err := r.Cookie(cookieName)
	provided := r.PostForm.Get("proof")
	if err != nil || len(provided) < 32 || len(provided) != len(proof.Value) || subtle.ConstantTimeCompare([]byte(provided), []byte(proof.Value)) != 1 {
		s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: "Open the link from your email again to continue.", BackURL: page.BackURL}, 400)
		return
	}
	page.Proof = provided
	current, err := s.checkoutSignupOffer(r, signup.offerValues())
	if err != nil || current.AmountCents != signup.AmountCents || current.Recurring != signup.Recurring {
		page.Confirm, page.Error = false, "This offer has changed. Review checkout before continuing."
		s.renderCheckoutSignup(w, r, page, 409)
		return
	}
	// The same attestation API used by free signup creates or links the account.
	// Resolve it before consuming the link, making a temporary outage retryable.
	personID := ""
	if s.directory != nil {
		account, accountErr := s.directory.VerifiedAccount(r.Context(), subscriber.Email, hex.EncodeToString(hash))
		if accountErr != nil {
			page.Error = "We couldn’t connect your account yet. Please try again."
			s.renderCheckoutSignup(w, r, page, 503)
			return
		}
		personID = account.PersonID
	} else if s.config.DemoMode {
		personID = subscriber.PersonID
		if personID == "" {
			personID = subscriber.ID
		}
	} else {
		page.Error = "Email signup is temporarily unavailable. Please try again shortly."
		s.renderCheckoutSignup(w, r, page, 503)
		return
	}
	subscriber, err = s.store.GetOrCreateSubscriber(r.Context(), subscriber.Email, personID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if err = s.store.ConsumeCheckoutSignup(r.Context(), hash, time.Now().UTC()); err != nil {
		if errors.Is(err, ErrNotFound) {
			s.renderCheckoutSignup(w, r, checkoutSignupPage{Error: "This link has already been used. Return to checkout to continue.", BackURL: page.BackURL}, 410)
			return
		}
		s.internalError(w, err)
		return
	}
	// Mailbox proof establishes reader identity, never editorial/admin roles.
	user := &User{Author: Author{PersonID: subscriber.PersonID}, Email: subscriber.Email, SubscriberID: subscriber.ID, Subscriber: subscriber.Active(time.Now()), Membership: MemberNone}
	if err = s.sessions.CreateContext(r.Context(), w, user); err != nil {
		s.internalError(w, err)
		return
	}
	s.sessions.expireCookie(w, cookieName)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, "/checkout?verified_signup="+url.QueryEscape(raw), http.StatusSeeOther)
}

func (s *Server) checkoutSignupForUser(r *http.Request, user *User) (*CheckoutSignup, error) {
	hash, ok := subscriberTokenDigest(r.URL.Query().Get("verified_signup"))
	if !ok || user == nil || user.PersonID == "" {
		return nil, ErrNotFound
	}
	signup, err := s.store.CheckoutSignup(r.Context(), hash, time.Now())
	if err != nil {
		return nil, err
	}
	if signup.ConsumedAt == nil || !signup.ConsumedAt.Add(commerceQuoteTTL).After(time.Now()) {
		return nil, ErrNotFound
	}
	sub, err := s.store.SubscriberByID(r.Context(), signup.SubscriberID)
	if err != nil {
		return nil, err
	}
	if sub.PersonID != user.PersonID || !strings.EqualFold(sub.Email, user.Email) {
		return nil, ErrNotFound
	}
	return signup, nil
}
