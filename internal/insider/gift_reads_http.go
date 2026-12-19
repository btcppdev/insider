package insider

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type giftPage struct {
	Link                    *GiftLink
	Allowance               MemberGiftAllowance
	Manage, CanRead, CanBuy bool
	ClaimURL, LoginURL      string
}

func (s *Server) giftToken(id string) string {
	mac := hmac.New(sha256.New, s.config.TrackingSecret)
	mac.Write([]byte("insider-gift-v1\n" + id))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) giftURL(link *GiftLink) string {
	return strings.TrimRight(s.config.BaseURL, "/") + "/g/" + link.ID + "/" + s.giftToken(link.ID)
}

// Reading a page must never create a gift link or consume a prepaid read.
func (s *Server) articleGiftLink(ctx context.Context, publicationID, personID string) (*GiftLink, error) {
	links, err := s.store.GiftLinksByPerson(ctx, personID)
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		if link.PublicationID == publicationID {
			link.URL = s.giftURL(link)
			return link, nil
		}
	}
	return nil, nil
}

func (s *Server) giftViewerCanRead(r *http.Request, p *Publication) (bool, error) {
	user, _ := s.sessions.Current(r)
	if user.CanRead(p, time.Now().UTC()) {
		return true, nil
	}
	if user == nil || user.PersonID == "" {
		return false, nil
	}
	return s.store.HasPaidAccess(r.Context(), user.PersonID, p.ID, time.Now().UTC())
}

func (s *Server) shareArticle(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || p.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	page := &giftPage{Manage: true, CanBuy: p.EffectiveAccess(time.Now().UTC()) == AccessMembers}
	page.CanRead, err = s.giftViewerCanRead(r, p)
	if err != nil {
		s.internalError(w, err)
		return
	}
	user, _ := s.sessions.Current(r)
	if user != nil && user.PersonID != "" {
		page.Link, err = s.articleGiftLink(r.Context(), p.ID, user.PersonID)
		if err != nil {
			s.internalError(w, err)
			return
		}
	}
	s.renderGiftPage(w, r, p, page)
}

func (s *Server) manageGiftLink(w http.ResponseWriter, r *http.Request) {
	user, _ := s.sessions.Current(r)
	if user == nil || user.PersonID == "" {
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(r.URL.Path), http.StatusSeeOther)
		return
	}
	link, err := s.store.GiftLink(r.Context(), r.PathValue("id"))
	if err != nil || link.PersonID != user.PersonID {
		http.NotFound(w, r)
		return
	}
	p, err := s.store.GetByID(r.Context(), link.PublicationID)
	if err != nil || p.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	canRead, err := s.giftViewerCanRead(r, p)
	if err != nil {
		s.internalError(w, err)
		return
	}
	link.URL = s.giftURL(link)
	s.renderGiftPage(w, r, p, &giftPage{Link: link, Manage: true, CanRead: canRead, CanBuy: p.EffectiveAccess(time.Now().UTC()) == AccessMembers})
}

func (s *Server) resolveGift(r *http.Request) (*GiftLink, *Publication, error) {
	id, token := r.PathValue("id"), r.PathValue("token")
	if len(s.config.TrackingSecret) == 0 || !validUUID(id) || !hmac.Equal([]byte(token), []byte(s.giftToken(id))) {
		return nil, nil, ErrNotFound
	}
	link, err := s.store.GiftLink(r.Context(), id)
	if err != nil {
		return nil, nil, err
	}
	p, err := s.store.GetByID(r.Context(), link.PublicationID)
	if err != nil || p.Status != StatusPublished {
		return nil, nil, ErrNotFound
	}
	return link, p, nil
}

func (s *Server) giftRead(w http.ResponseWriter, r *http.Request) {
	link, p, err := s.resolveGift(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	canRead, err := s.giftViewerCanRead(r, p)
	if err != nil {
		s.internalError(w, err)
		return
	}
	s.renderGiftPage(w, r, p, &giftPage{Link: link, CanRead: canRead, ClaimURL: r.URL.Path + "/claim", LoginURL: "/auth/login?return_to=" + url.QueryEscape(r.URL.Path)})
}

func (s *Server) renderGiftPage(w http.ResponseWriter, r *http.Request, p *Publication, page *giftPage) {
	w.Header().Set("Cache-Control", "private, no-store")
	if page.Manage {
		if user, _ := s.sessions.Current(r); user != nil && user.PersonID != "" {
			var err error
			page.Allowance, err = s.store.MemberGiftAllowance(r.Context(), user.PersonID, time.Now().UTC())
			if err != nil {
				s.internalError(w, err)
				return
			}
		}
	}
	w.Header().Set("X-Robots-Tag", "noindex, noarchive")
	w.Header().Set("Referrer-Policy", "no-referrer")
	title := "A free read · " + p.Title
	if page.Manage {
		title = "Share this article · " + p.Title
	}
	social := s.socialMetadata(p)
	if !page.Manage && page.Link != nil {
		social.URL = s.giftURL(page.Link)
		social.Title = "A free read · " + p.Title
		social.Description = "A reader has shared access to this article with you."
	}
	s.render(w, r, "gift_reads.tmpl", pageData{Title: title, Description: p.Dek, BodyClass: "article-page gift-page", Publication: p, GiftPage: page,
		Social: social, CanonicalURL: strings.TrimRight(s.config.BaseURL, "/") + "/p/" + p.Slug, Notice: r.URL.Query().Get("notice")})
}

func (s *Server) claimGiftRead(w http.ResponseWriter, r *http.Request) {
	link, p, err := s.resolveGift(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	returnTo := strings.TrimSuffix(r.URL.Path, "/claim")
	user, _ := s.sessions.Current(r)
	if user == nil || user.PersonID == "" {
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(returnTo), http.StatusSeeOther)
		return
	}
	if !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if s.rejectClosedPurchase(w, r) {
		return
	}
	// Existing access also needs no paid gift; the store independently checks
	// durable memberships and article grants while holding its claim lock.
	if !user.CanRead(p, time.Now().UTC()) {
		_, err = s.store.ClaimGiftRead(r.Context(), link.ID, user.PersonID, time.Now().UTC())
		if errors.Is(err, ErrGiftExhausted) {
			http.Redirect(w, r, returnTo+"?notice="+url.QueryEscape("All gift reads have been claimed."), http.StatusSeeOther)
			return
		}
		if errors.Is(err, ErrGiftUnavailable) {
			http.Error(w, "This gift is unavailable.", http.StatusConflict)
			return
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
	}
	http.Redirect(w, r, "/p/"+p.Slug, http.StatusSeeOther)
}

func (s *Server) createGiftCheckout(w http.ResponseWriter, r *http.Request) {
	if s.rejectLegacyCheckout(w) || s.rejectClosedPurchase(w, r) {
		return
	}
	if len(s.config.TrackingSecret) == 0 {
		http.Error(w, "Sharing is not configured.", http.StatusServiceUnavailable)
		return
	}
	p, err := s.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || p.Status != StatusPublished || p.EffectiveAccess(time.Now().UTC()) != AccessMembers {
		http.NotFound(w, r)
		return
	}
	user, _ := s.sessions.Current(r)
	shareURL := "/p/" + p.Slug + "/share"
	if user == nil || user.PersonID == "" {
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(shareURL), http.StatusSeeOther)
		return
	}
	if !s.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid checkout.", http.StatusBadRequest)
		return
	}
	quantityText := r.FormValue("quantity")
	if quantityText == "custom" {
		quantityText = r.FormValue("custom_quantity")
	}
	quantity, err := strconv.Atoi(quantityText)
	includeBuyer := r.FormValue("include_buyer") == "yes"
	amount, priceErr := giftPrice(quantity, includeBuyer)
	if err != nil || priceErr != nil || (r.FormValue("include_buyer") != "" && !includeBuyer) {
		http.Error(w, "Choose between 1 and 1,000 gift reads.", http.StatusBadRequest)
		return
	}
	if includeBuyer {
		canRead, err := s.giftViewerCanRead(r, p)
		if err != nil {
			s.internalError(w, err)
			return
		}
		if canRead {
			http.Redirect(w, r, shareURL+"?notice="+url.QueryEscape("You already have access. Choose gift reads only."), http.StatusSeeOther)
			return
		}
	}
	requestID, provider := r.FormValue("request_id"), r.FormValue("payment_provider")
	expiresAt, err := time.Parse(time.RFC3339, r.FormValue("quote_expires_at"))
	if !validTipID(requestID) || (provider != "stripe" && provider != "opennode") || err != nil || !expiresAt.After(time.Now().UTC()) || expiresAt.After(time.Now().UTC().Add(commerceQuoteMaxFuture)) {
		http.Error(w, "This checkout has expired. Reload and try again.", http.StatusBadRequest)
		return
	}
	link, err := s.store.EnsureGiftLink(r.Context(), p.ID, user.PersonID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	manageURL := strings.TrimRight(s.config.BaseURL, "/") + "/account/gifts/" + link.ID
	payload := openAccessCheckoutRequest{RequestID: requestID, ProductCode: giftReadsProduct, ResourceID: p.ID, PersonID: user.PersonID,
		GiftLinkID: link.ID, GiftQuantity: quantity, GiftIncludeBuyer: includeBuyer, AmountCents: amount, Currency: "USD", PaymentProvider: provider, QuoteExpiresAt: expiresAt,
		SuccessURL: manageURL + "?notice=" + url.QueryEscape("Your gift reads will appear here after payment is verified."), CancelURL: strings.TrimRight(s.config.BaseURL, "/") + shareURL}
	campaign, err := s.store.OpenAccessCampaign(r.Context(), p.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		s.internalError(w, err)
		return
	}
	if campaign != nil && campaign.State == OpenAccessFunding {
		payload.ContributionPublicationID = p.ID
	}
	if s.config.DemoMode {
		now := time.Now().UTC()
		err = s.store.ApplyGiftPurchaseEvent(r.Context(), GiftPurchaseEvent{EventID: "demo-" + requestID, LinkID: link.ID, PublicationID: p.ID, PersonID: user.PersonID, SourceReference: "demo-" + requestID, Kind: OpenAccessSettled, Quantity: quantity, IncludeBuyer: includeBuyer, AmountCents: amount, OccurredAt: now, ContributionPublicationID: payload.ContributionPublicationID})
		if err == nil && payload.ContributionPublicationID != "" {
			_, _, err = s.store.ApplyOpenAccessEvent(r.Context(), OpenAccessContributionEvent{EventID: "gift-funding:demo-" + requestID, PublicationID: p.ID, Kind: OpenAccessSettled, Source: OpenAccessDirectFunding, SourceReference: "demo-" + requestID, PersonID: user.PersonID, AmountCents: amount, OccurredAt: now})
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
		http.Redirect(w, r, manageURL, http.StatusSeeOther)
		return
	}
	if s.config.CommerceCheckoutEndpoint == "" || s.config.CommerceToken == "" {
		http.Error(w, "Checkout is not configured.", http.StatusServiceUnavailable)
		return
	}
	var checkout openAccessCheckoutResponse
	if err := s.commerceAPI(r, payload, &checkout); err != nil {
		s.logger.Printf("gift checkout: %v", err)
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	target, err := url.Parse(checkout.CheckoutURL)
	if err != nil || !target.IsAbs() || target.Host == "" || (target.Scheme != "https" && target.Scheme != "http") {
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

func (s *Server) fulfillGiftPurchase(w http.ResponseWriter, r *http.Request, p openAccessFulfillmentPayload) {
	if p.ContributionPublicationID != "" && p.ContributionPublicationID != p.ResourceID || p.PublicCredit != nil {
		writeJSONError(w, "invalid gift funding details", http.StatusBadRequest)
		return
	}
	event := GiftPurchaseEvent{EventID: p.EventID, LinkID: p.GiftLinkID, PublicationID: p.ResourceID, PersonID: p.PersonID, SourceReference: p.SourceReference,
		Kind: p.EventKind, Quantity: p.GiftQuantity, IncludeBuyer: p.GiftIncludeBuyer, AmountCents: p.AmountCents - p.TaxCents, ReversesEventID: p.ReversesEventID, AccessAction: p.AccessAction, OccurredAt: p.OccurredAt, ContributionPublicationID: p.ContributionPublicationID}
	if err := s.store.ApplyGiftPurchaseEvent(r.Context(), event); err != nil {
		s.openAccessJSONError(w, err)
		return
	}
	if p.ContributionPublicationID != "" {
		amount := event.AmountCents
		if p.EventKind == OpenAccessReversed {
			if p.AdjustmentAmountCents > 0 {
				amount = giftRefundContribution(p.AdjustmentAmountCents, event.AmountCents, p.AmountCents)
			} else if p.SettledSats > 0 {
				amount = giftRefundContribution(p.AdjustmentAmountSatoshis, event.AmountCents, p.SettledSats)
			}
		}
		if amount > 0 {
			funding := OpenAccessContributionEvent{EventID: "gift-funding:" + p.EventID, PublicationID: p.ResourceID, Kind: p.EventKind, Source: OpenAccessDirectFunding, SourceReference: p.SourceReference, PersonID: p.PersonID, AmountCents: amount, OccurredAt: p.OccurredAt}
			if p.ReversesEventID != "" {
				funding.ReversesEventID = "gift-funding:" + p.ReversesEventID
			}
			if _, _, err := s.store.ApplyOpenAccessEvent(r.Context(), funding); err != nil {
				s.openAccessJSONError(w, err)
				return
			}
		}
	}
	var err error
	if p.EventKind == OpenAccessSettled {
		err = s.saveAndSendReceipt(r, p)
	} else {
		err = s.saveAndSendReceiptAdjustment(r, p)
	}
	if err != nil {
		s.openAccessJSONError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "gift_reads": true})
}

func giftRefundContribution(refunded, subtotal, total int64) int64 {
	if refunded <= 0 || subtotal <= 0 || total <= 0 {
		return 0
	}
	amount := new(big.Int).Mul(big.NewInt(refunded), big.NewInt(subtotal))
	return amount.Quo(amount, big.NewInt(total)).Int64()
}
