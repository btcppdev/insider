package insider

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (server *Server) createMembershipCheckout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if server.rejectClosedPurchase(w, r) {
		return
	}
	user, _ := server.sessions.Current(r)
	if user == nil || strings.TrimSpace(user.PersonID) == "" {
		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			http.Error(w, "Sign in again to continue checkout.", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape("/account"), http.StatusSeeOther)
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid checkout request", http.StatusBadRequest)
		return
	}
	billingMode := strings.TrimSpace(r.FormValue("billing_mode"))
	if r.FormValue("checkout_flow") == "focused" {
		billingMode = "fixed_term"
		if r.FormValue("payment_provider") == "stripe" && server.recurringMembershipAvailable() {
			billingMode = "recurring"
		}
		active, err := server.store.HasMembershipAccess(r.Context(), user.PersonID, time.Now())
		if err != nil {
			server.internalError(w, err)
			return
		}
		if active {
			redirectCheckout(w, r, checkoutReturn(r.FormValue("return_to")))
			return
		}
		billing, message := server.loadAccountBilling(r.Context(), user.PersonID)
		if message != "" {
			http.Error(w, "We could not check your current subscription. Please try again.", 503)
			return
		}
		if billing != nil {
			redirectCheckout(w, r, "/account")
			return
		}
	}
	if billingMode != "" && billingMode != "fixed_term" && billingMode != "recurring" {
		http.Error(w, "Choose a valid billing mode.", http.StatusBadRequest)
		return
	}
	if billingMode != "recurring" && server.rejectLegacyCheckout(w) {
		return
	}
	if billingMode == "recurring" && (!server.recurringMembershipAvailable() || r.FormValue("renewal_consent") != "yes" || r.FormValue("payment_provider") != "stripe") {
		http.Error(w, "Recurring membership requires card payment and confirmation of automatic renewal.", http.StatusBadRequest)
		return
	}
	requestID := strings.TrimSpace(r.FormValue("request_id"))
	paymentProvider := strings.ToLower(strings.TrimSpace(r.FormValue("payment_provider")))
	quoteExpiresAt, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(r.FormValue("quote_expires_at")))
	if !validTipID(requestID) || (paymentProvider != "stripe" && paymentProvider != "opennode") || parseErr != nil ||
		!quoteExpiresAt.After(time.Now().UTC()) || quoteExpiresAt.After(time.Now().UTC().Add(commerceQuoteMaxFuture)) {
		http.Error(w, "This checkout is invalid or expired. Reload your account and try again.", http.StatusBadRequest)
		return
	}
	productCode, amountCents, term := openAccessAnnualProduct, AnnualMembershipCents, "year"
	if strings.TrimSpace(r.FormValue("term")) == "monthly" {
		productCode, amountCents, term = monthlyMembershipProduct, MonthlyMembershipCents, "month"
	} else if strings.TrimSpace(r.FormValue("term")) != "annual" {
		http.Error(w, "Choose a monthly or annual membership.", http.StatusBadRequest)
		return
	}
	accountURL := strings.TrimRight(server.config.BaseURL, "/") + "/account"
	payload := openAccessCheckoutRequest{
		BillingMode: billingMode,
		RequestID:   requestID, ProductCode: productCode, PersonID: user.PersonID,
		AmountCents: amountCents, Currency: "USD", PaymentProvider: paymentProvider, QuoteExpiresAt: quoteExpiresAt.UTC(),
		SuccessURL: accountURL + "?notice=" + url.QueryEscape("Checkout completed. Your membership will appear after payment is verified."), CancelURL: accountURL,
	}
	if r.FormValue("checkout_flow") == "focused" {
		payload.SuccessURL = checkoutCompletionURL(server.config.BaseURL, r.FormValue("return_to"), "")
		payload.CancelURL = strings.TrimRight(server.config.BaseURL, "/") + "/checkout?return_to=" + url.QueryEscape(checkoutReturn(r.FormValue("return_to"))) + "&term=" + url.QueryEscape(r.FormValue("term"))
		// Resolve attribution from the article on the server, never from a
		// browser-supplied campaign ID or amount.
		returnTo := checkoutReturn(r.FormValue("return_to"))
		if strings.HasPrefix(returnTo, "/p/") {
			article, err := server.store.GetBySlug(r.Context(), strings.TrimPrefix(returnTo, "/p/"))
			if err != nil && !errors.Is(err, ErrNotFound) {
				server.internalError(w, err)
				return
			}
			if article != nil && article.Status == StatusPublished {
				campaign, err := server.store.OpenAccessCampaign(r.Context(), article.ID)
				if err != nil && !errors.Is(err, ErrNotFound) {
					server.internalError(w, err)
					return
				}
				if campaign != nil && campaign.State == OpenAccessFunding && article.EffectiveAccess(time.Now()) == AccessMembers {
					payload.ContributionPublicationID = article.ID
				}
			}
		}
	}
	if server.config.DemoMode {
		startsAt := time.Now().UTC()
		endsAt := startsAt.AddDate(0, 1, 0)
		if term == "year" {
			endsAt = startsAt.AddDate(1, 0, 0)
		}
		event := MembershipCommerceEvent{
			EventID: "demo-" + requestID, Kind: OpenAccessSettled, ProductCode: productCode,
			SourceReference: "demo-" + requestID, PersonID: user.PersonID, AmountCents: amountCents,
			OccurredAt: startsAt, AccessStartsAt: startsAt, AccessEndsAt: endsAt,
		}
		var err error
		if payload.ContributionPublicationID != "" {
			source, _ := openAccessSourceForProduct(productCode)
			_, _, err = server.store.ApplyOpenAccessEvent(r.Context(), OpenAccessContributionEvent{
				EventID: event.EventID, PublicationID: payload.ContributionPublicationID, Kind: event.Kind,
				Source: source, SourceReference: event.SourceReference, PersonID: event.PersonID, AmountCents: event.AmountCents,
				OccurredAt: event.OccurredAt, AccessStartsAt: event.AccessStartsAt, AccessEndsAt: event.AccessEndsAt,
			})
		} else {
			err = server.store.ApplyMembershipEvent(r.Context(), event)
		}
		if err != nil {
			server.internalError(w, err)
			return
		}
		if r.FormValue("checkout_flow") == "focused" {
			redirectCheckout(w, r, payload.SuccessURL)
			return
		}
		http.Redirect(w, r, "/account?notice="+url.QueryEscape("Demo "+term+" membership activated."), http.StatusSeeOther)
		return
	}
	if strings.TrimSpace(server.config.CommerceCheckoutEndpoint) == "" || strings.TrimSpace(server.config.CommerceToken) == "" {
		http.Error(w, "Checkout is not configured.", http.StatusServiceUnavailable)
		return
	}
	var checkout openAccessCheckoutResponse
	if err := server.commerceAPI(r, payload, &checkout); err != nil {
		server.logger.Printf("create membership checkout: %v", err)
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	checkoutURL, err := url.Parse(strings.TrimSpace(checkout.CheckoutURL))
	if err != nil || !checkoutURL.IsAbs() || (checkoutURL.Scheme != "https" && checkoutURL.Scheme != "http") || checkoutURL.Host == "" {
		server.logger.Printf("create membership checkout: shared commerce returned an invalid URL")
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	server.recordFunnelCheckout(r, payload, checkout)
	if checkout.InlineCheckout && server.finishReaderCheckout(w, r, requestID, paymentProvider, r.FormValue("return_to")) {
		return
	}
	redirectCheckout(w, r, checkoutURL.String())
}

type accountPage struct {
	TicketBenefit      *ticketBenefit
	TicketBenefitError string
	RecurringAvailable bool
	Billing            *billingStatus
	BillingError       string
	Tier               string
	NewsletterStatus   string
	Email              string
	PreferencesURL     string
	MembershipActive   bool
	Receipts           []Receipt
	GiftLinks          []*GiftLink
	MemberGifts        MemberGiftAllowance
}

func (server *Server) account(w http.ResponseWriter, r *http.Request) {
	user, _ := server.sessions.Current(r)
	if user == nil || strings.TrimSpace(user.PersonID) == "" {
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape("/account"), http.StatusSeeOther)
		return
	}
	now := time.Now().UTC()
	membership, err := server.store.HasMembershipAccess(r.Context(), user.PersonID, now)
	if err != nil {
		server.internalError(w, err)
		return
	}
	subscriber, err := server.store.SubscriberByPersonID(r.Context(), user.PersonID)
	if errors.Is(err, ErrNotFound) && strings.TrimSpace(user.Email) != "" {
		subscriber, err = server.store.GetOrCreateSubscriber(r.Context(), user.Email, user.PersonID)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		server.internalError(w, err)
		return
	}
	page := &accountPage{Tier: "none", NewsletterStatus: "not_subscribed", Email: user.Email, MembershipActive: membership}
	if membership {
		page.Tier = "paid"
	}
	if subscriber != nil {
		page.Email = subscriber.Email
		for _, preference := range subscriber.Preferences {
			if preference.Status == SubscriptionSubscribed {
				page.NewsletterStatus = "subscribed"
				if !membership {
					page.Tier = "free"
				}
				break
			}
		}
		preferenceToken := signedSubscriberLink(server.config.TrackingSecret, subscriberLinkPreferences, subscriber.ID, "", now.Add(180*24*time.Hour))
		page.PreferencesURL = "/preferences/" + url.PathEscape(preferenceToken)
	}
	receipts, err := server.store.ReceiptsByPerson(r.Context(), user.PersonID)
	if err != nil {
		server.internalError(w, err)
		return
	}
	page.Receipts = receipts
	page.GiftLinks, err = server.store.GiftLinksByPerson(r.Context(), user.PersonID)
	if err != nil {
		server.internalError(w, err)
		return
	}
	page.MemberGifts, err = server.store.MemberGiftAllowance(r.Context(), user.PersonID, now)
	if err != nil {
		server.internalError(w, err)
		return
	}
	page.Billing, page.BillingError = server.loadAccountBilling(r.Context(), user.PersonID)
	page.RecurringAvailable = server.recurringMembershipAvailable()
	page.TicketBenefit, page.TicketBenefitError = server.loadTicketBenefit(r.Context(), user.PersonID)
	server.render(w, r, "account.tmpl", pageData{
		Title: "Your account · bitcoin++ Insider", Description: "Manage your bitcoin++ Insider access and email delivery.",
		BodyClass: "account-page", User: user, Account: page,
	})
}

func (server *Server) recurringMembershipAvailable() bool {
	return server.config.RecurringMembershipEnabled && !server.config.DemoMode &&
		strings.TrimSpace(server.config.CommerceCheckoutEndpoint) != "" &&
		strings.TrimSpace(server.config.CommerceManagementEndpoint) != "" &&
		strings.TrimSpace(server.config.CommerceToken) != ""
}

func (server *Server) accountReceipt(w http.ResponseWriter, r *http.Request) {
	user, _ := server.sessions.Current(r)
	if user == nil || strings.TrimSpace(user.PersonID) == "" {
		returnTo := "/account/receipts/" + url.PathEscape(r.PathValue("id"))
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(returnTo), http.StatusSeeOther)
		return
	}
	receipt, err := server.store.ReceiptByIDForPerson(r.Context(), user.PersonID, r.PathValue("id"))
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		server.internalError(w, err)
		return
	}
	server.render(w, r, "receipt.tmpl", pageData{
		Title:       "Receipt " + receipt.ReceiptNumber + " · bitcoin++ Insider",
		Description: "bitcoin++ Insider payment receipt.", BodyClass: "receipt-page", User: user, Receipt: receipt,
	})
}
