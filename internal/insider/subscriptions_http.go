package insider

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

const (
	subscriberConfirmationLifetime = 48 * time.Hour
	subscriberPreferenceLifetime   = 90 * 24 * time.Hour
)

type subscriberPreferenceView struct {
	Definition NewsletterStream
	Preference SubscriptionPreference
}

type subscriberPreferencePage struct {
	Snapshot    string
	Token       string
	Email       string
	Streams     []subscriberPreferenceView
	ActiveCount int
	PausedUntil *time.Time
	Notice      string
	Error       string
}

type subscriptionRequestPage struct {
	Email          string
	Stream         NewsletterStream
	Error          string
	DemoConfirmURL string
}

type transactionalEmailRequest struct {
	SubscriberID   string `json:"subscriber_id,omitempty"`
	PersonID       string `json:"person_id,omitempty"`
	SchemaVersion  int    `json:"schema_version"`
	Kind           string `json:"kind"`
	IdempotencyKey string `json:"idempotency_key"`
	Recipient      struct {
		Email string `json:"email"`
	} `json:"recipient"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html"`
}

func (server *Server) requestSubscription(w http.ResponseWriter, r *http.Request) {
	if server.rejectClosedPurchase(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		server.renderSubscriptionRequest(w, r, subscriptionRequestPage{Error: "That signup request was invalid."}, http.StatusBadRequest)
		return
	}
	stream, ok := newsletterStream(strings.TrimSpace(r.FormValue("stream")))
	if !ok {
		server.renderSubscriptionRequest(w, r, subscriptionRequestPage{Error: "Choose a valid Insider publication."}, http.StatusBadRequest)
		return
	}
	address, err := mail.ParseAddress(strings.TrimSpace(r.FormValue("email")))
	if err != nil || normalizeEmail(address.Address) == "" {
		server.renderSubscriptionRequest(w, r, subscriptionRequestPage{Email: r.FormValue("email"), Stream: stream, Error: "Enter a valid email address."}, http.StatusBadRequest)
		return
	}
	email := normalizeEmail(address.Address)
	personID := ""
	if user, _ := server.sessions.Current(r); user != nil && normalizeEmail(user.Email) == email {
		personID = user.PersonID
	}
	subscriber, err := server.store.GetOrCreateSubscriber(r.Context(), email, personID)
	if err != nil {
		server.internalError(w, err)
		return
	}
	now := time.Now().UTC()
	raw, token, err := NewSubscriberToken(subscriber.ID, SubscriberTokenConfirmation, stream.ID, "web:"+stream.ID, now, subscriberConfirmationLifetime)
	if err != nil {
		server.internalError(w, err)
		return
	}
	if err := server.store.SaveSubscriberToken(r.Context(), token); err != nil {
		server.internalError(w, err)
		return
	}
	confirmationURL := strings.TrimRight(server.config.BaseURL, "/") + "/subscriptions/confirm?token=" + url.QueryEscape(raw)
	if err := server.sendSubscriptionConfirmation(r, subscriber, stream, confirmationURL, token); err != nil {
		if !(server.config.DemoMode && errors.Is(err, ErrDestinationNotConfigured)) {
			server.logger.Printf("send Insider subscription confirmation: %v", err)
			server.renderSubscriptionRequest(w, r, subscriptionRequestPage{Email: email, Stream: stream, Error: "We could not send that confirmation. Try again."}, http.StatusServiceUnavailable)
			return
		}
	}
	page := subscriptionRequestPage{Email: email, Stream: stream}
	if server.config.DemoMode && strings.TrimSpace(server.config.MailerEndpoint) == "" {
		page.DemoConfirmURL = confirmationURL
	}
	server.renderSubscriptionRequest(w, r, page, http.StatusOK)
}

func (server *Server) sendSubscriptionConfirmation(r *http.Request, subscriber *Subscriber, stream NewsletterStream, confirmationURL string, token *SubscriberToken) error {
	requestBody := transactionalEmailRequest{
		SubscriberID: subscriber.ID, PersonID: subscriber.PersonID, SchemaVersion: 1, Kind: "insider.subscription_confirmation",
		IdempotencyKey: "insider-subscription-confirmation:" + fmt.Sprintf("%x", token.TokenHash),
		Subject:        "Confirm your " + stream.Name + " subscription",
		Text: "Confirm your free Bitcoin++ Insider Edition email subscription:\n\n" + confirmationURL +
			"\n\nThis confirms only " + stream.Name + ". Membership and purchases never opt you into email.",
	}
	requestBody.Recipient.Email = subscriber.Email
	escapedURL, escapedName := html.EscapeString(confirmationURL), html.EscapeString(stream.Name)
	requestBody.HTML = `<!doctype html><html><body style="margin:0;background:#080808;color:#f4f0e7;font-family:Arial,sans-serif"><div style="max-width:620px;margin:auto;padding:34px"><p style="color:#9bea38;font:700 12px monospace;letter-spacing:.12em">BITCOIN++ / INSIDER EDITION</p><h1 style="font-size:32px">Confirm ` + escapedName + `</h1><p style="line-height:1.6;color:#c8c3b8">Confirming creates or links your free bitcoin++ account and subscribes you to this email stream. It does not start a paid membership or select other newsletters.</p><p><a style="display:inline-block;padding:14px 18px;background:#f4f0e7;color:#080808;font-weight:700;text-decoration:none" href="` + escapedURL + `">Confirm subscription →</a></p><p style="margin-top:34px;color:#8d897f;font-size:12px">Memberships and purchases never imply newsletter consent. This link expires in 48 hours.</p></div></body></html>`
	return server.enqueueTransactionalEmail(r.Context(), requestBody)
}

func (server *Server) renderSubscriptionRequest(w http.ResponseWriter, r *http.Request, page subscriptionRequestPage, status int) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	server.render(w, r, "subscription_requested.tmpl", pageData{
		Title: "Check your inbox · Bitcoin++ Insider", BodyClass: "subscriber-page", SubscriptionRequest: &page,
	})
}

func (server *Server) confirmSubscription(w http.ResponseWriter, r *http.Request) {
	if server.rejectClosedPurchase(w, r) {
		return
	}
	digest, ok := subscriberTokenDigest(r.URL.Query().Get("token"))
	if !ok {
		http.Error(w, "That confirmation link is invalid or expired.", http.StatusGone)
		return
	}
	subscriber, err := server.store.ConfirmSubscription(r.Context(), digest, time.Now().UTC())
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			http.Error(w, "That confirmation link is invalid, expired, or already used.", http.StatusGone)
			return
		}
		server.internalError(w, err)
		return
	}
	if server.directory != nil {
		if store, ok := server.store.(*PostgresStore); ok {
			if err := server.syncDirectorySubscriber(r.Context(), store, subscriber.ID); err != nil {
				http.Error(w, "Your email is confirmed. Account setup is pending and will retry automatically. Please return shortly to sign in.", http.StatusServiceUnavailable)
				return
			}
			subscriber, err = store.SubscriberByID(r.Context(), subscriber.ID)
			if err != nil {
				server.internalError(w, err)
				return
			}
		}
	}
	raw, token, err := NewSubscriberToken(subscriber.ID, SubscriberTokenPreferences, "", "confirmed-subscription", time.Now().UTC(), subscriberPreferenceLifetime)
	if err != nil {
		server.internalError(w, err)
		return
	}
	if err := server.store.SaveSubscriberToken(r.Context(), token); err != nil {
		server.internalError(w, err)
		return
	}
	user, _ := server.sessions.Current(r)
	if user == nil || (subscriber.PersonID != "" && user.PersonID != subscriber.PersonID) || normalizeEmail(user.Email) != normalizeEmail(subscriber.Email) {
		user = &User{Membership: MemberNone}
	}
	user.Subscriber = subscriber.Active(time.Now().UTC())
	user.SubscriberID = subscriber.ID
	if subscriber.PersonID != "" {
		user.PersonID = subscriber.PersonID
	}
	if user.Email == "" {
		user.Email = subscriber.Email
	}
	if err := server.sessions.CreateContext(r.Context(), w, user); err != nil {
		http.Error(w, "This subscription is unavailable.", http.StatusGone)
		return
	}
	destination := "/preferences/" + url.PathEscape(raw) + "?notice=" + url.QueryEscape("Subscription confirmed. Choose anything else you want to receive.")
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

func (server *Server) subscriberPreferences(w http.ResponseWriter, r *http.Request) {
	server.renderSubscriberPreferences(w, r, strings.TrimSpace(r.PathValue("token")), "", http.StatusOK)
}

func (server *Server) updateSubscriberPreferences(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimSpace(r.PathValue("token"))
	subscriber, err := server.subscriberForPreferenceLink(r, raw)
	if err != nil {
		server.renderSubscriberPreferences(w, r, raw, "That preference link is invalid or expired.", http.StatusGone)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		server.renderSubscriberPreferences(w, r, raw, "That preference form was invalid.", http.StatusBadRequest)
		return
	}
	if server.directory != nil && r.FormValue("snapshot") != preferenceSnapshot(subscriber) {
		server.renderSubscriberPreferences(w, r, raw, "Your preferences changed. Review the current choices and save again.", http.StatusConflict)
		return
	}
	selected := make(map[string]bool, len(r.Form["streams"]))
	for _, stream := range r.Form["streams"] {
		if validNewsletterStream(stream) {
			selected[stream] = true
		}
	}
	current := make(map[string]SubscriptionPreference, len(subscriber.Preferences))
	for _, preference := range subscriber.Preferences {
		current[preference.Stream] = preference
	}
	unsubscribeAll := r.FormValue("action") == "unsubscribe_all"
	preferences := make([]SubscriptionPreference, 0, len(NewsletterStreams()))
	for _, definition := range NewsletterStreams() {
		preference := current[definition.ID]
		if preference.Stream == "" {
			preference = SubscriptionPreference{Stream: definition.ID, Status: SubscriptionNeverSelected, DeliveryMode: DeliveryAsPublished}
		}
		if unsubscribeAll || !selected[definition.ID] {
			if preference.Status != SubscriptionNeverSelected {
				preference.Status = SubscriptionUnsubscribed
			}
		} else {
			preference.Status = SubscriptionSubscribed
		}
		preference.DeliveryMode = DeliveryMode(strings.TrimSpace(r.FormValue("delivery." + definition.ID)))
		if preference.DeliveryMode != DeliveryWeeklyDigest || !definition.AllowDigest {
			preference.DeliveryMode = DeliveryAsPublished
		}
		preferences = append(preferences, preference)
	}
	now := time.Now().UTC()
	var pausedUntil *time.Time
	switch r.FormValue("pause") {
	case "", "none":
	case "7_days":
		value := now.AddDate(0, 0, 7)
		pausedUntil = &value
	case "30_days":
		value := now.AddDate(0, 0, 30)
		pausedUntil = &value
	default:
		server.renderSubscriberPreferences(w, r, raw, "Choose a valid pause period.", http.StatusBadRequest)
		return
	}
	if unsubscribeAll {
		pausedUntil = nil
	}
	if err := server.store.SaveSubscriberPreferences(r.Context(), subscriber.ID, preferences, pausedUntil, "passwordless-preference-link", now); err != nil {
		server.logger.Printf("save Insider preferences: %v", err)
		server.renderSubscriberPreferences(w, r, raw, "Unable to save your preferences.", http.StatusInternalServerError)
		return
	}
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}

	if user, _ := server.sessions.Current(r); user != nil && normalizeEmail(user.Email) == normalizeEmail(subscriber.Email) {
		user.Subscriber = !unsubscribeAll && subscriberActivePreferenceSet(preferences) && (pausedUntil == nil || !pausedUntil.After(now))
	}
	notice := "Insider delivery preferences saved."
	if unsubscribeAll {
		notice = "All Insider email delivery is off."
	}
	http.Redirect(w, r, "/preferences/"+url.PathEscape(raw)+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

func subscriberActivePreferenceSet(preferences []SubscriptionPreference) bool {
	for _, preference := range preferences {
		if preference.Status == SubscriptionSubscribed {
			return true
		}
	}
	return false
}

func (server *Server) renderSubscriberPreferences(w http.ResponseWriter, r *http.Request, raw, message string, status int) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	page := &subscriberPreferencePage{Token: raw, Notice: r.URL.Query().Get("notice"), Error: message}
	if subscriber, err := server.subscriberForPreferenceLink(r, raw); err == nil {
		page.Email, page.PausedUntil = subscriber.Email, subscriber.PausedUntil
		page.Snapshot = preferenceSnapshot(subscriber)
		current := make(map[string]SubscriptionPreference, len(subscriber.Preferences))
		for _, preference := range subscriber.Preferences {
			current[preference.Stream] = preference
		}
		for _, definition := range NewsletterStreams() {
			preference := current[definition.ID]
			if preference.Stream == "" {
				preference = SubscriptionPreference{Stream: definition.ID, Status: SubscriptionNeverSelected, DeliveryMode: DeliveryAsPublished}
			}
			if preference.Status == SubscriptionSubscribed {
				page.ActiveCount++
			}
			page.Streams = append(page.Streams, subscriberPreferenceView{Definition: definition, Preference: preference})
		}
	} else if message == "" {
		page.Error, status = "That preference link is invalid or expired.", http.StatusGone
	}
	w.WriteHeader(status)
	server.render(w, r, "preferences.tmpl", pageData{Title: "Email preferences · Bitcoin++ Insider", BodyClass: "subscriber-page", PreferencePage: page})
}

func (server *Server) subscriberForPreferenceLink(r *http.Request, raw string) (*Subscriber, error) {
	now := time.Now().UTC()
	if digest, ok := subscriberTokenDigest(raw); ok {
		return server.store.SubscriberByPreferenceToken(r.Context(), digest, now)
	}
	subscriberID, _, ok := parseSignedSubscriberLink(server.config.TrackingSecret, raw, subscriberLinkPreferences, now)
	if !ok {
		return nil, ErrNotFound
	}
	subscriber, err := server.store.SubscriberByID(r.Context(), subscriberID)
	if err != nil {
		return nil, err
	}
	allowed, err := server.sessionUserAllowed(r.Context(), &User{SubscriberID: subscriberID})
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrNotFound
	}
	return subscriber, nil
}

func preferenceSnapshot(s *Subscriber) string {
	type choice struct {
		Stream string
		Status SubscriptionStatus
		Mode   DeliveryMode
	}
	values := []choice{}
	for _, p := range s.Preferences {
		values = append(values, choice{p.Stream, p.Status, p.DeliveryMode})
	}
	b, _ := json.Marshal(struct {
		Choices []choice
		Pause   *time.Time
	}{values, s.PausedUntil})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
