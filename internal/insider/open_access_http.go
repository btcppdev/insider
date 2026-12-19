package insider

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	openAccessAnnualProduct  = "insider.membership.annual"
	openAccessArticleProduct = "insider.article"
	openAccessReleaseProduct = "insider.open-access"
	// Stripe requires Checkout sessions to expire at least 30 minutes after
	// creation. Give the request enough transit and processing time while
	// keeping the quote deliberately short-lived.
	commerceQuoteTTL       = 45 * time.Minute
	commerceQuoteMaxFuture = 50 * time.Minute
)

// The beta can enable tax-aware recurring billing without exposing the older
// fixed-term, article, and public-access checkout adapters.
func (server *Server) rejectLegacyCheckout(w http.ResponseWriter) bool {
	if !server.config.LegacyCheckoutDisabled {
		return false
	}
	http.Error(w, "This purchase option is currently unavailable.", http.StatusServiceUnavailable)
	return true
}

type openAccessCheckoutRequest struct {
	GiftLinkID                string              `json:"gift_link_id,omitempty"`
	GiftQuantity              int                 `json:"gift_quantity,omitempty"`
	GiftIncludeBuyer          bool                `json:"gift_include_buyer,omitempty"`
	BillingMode               string              `json:"billing_mode,omitempty"`
	RequestID                 string              `json:"request_id"`
	ProductCode               string              `json:"product_code"`
	ResourceID                string              `json:"resource_id,omitempty"`
	ContributionPublicationID string              `json:"contribution_publication_id,omitempty"`
	PersonID                  string              `json:"person_id"`
	AmountCents               int64               `json:"amount_cents"`
	Currency                  string              `json:"currency"`
	PaymentProvider           string              `json:"payment_provider"`
	QuoteExpiresAt            time.Time           `json:"quote_expires_at"`
	SuccessURL                string              `json:"success_url"`
	CancelURL                 string              `json:"cancel_url"`
	PublicCredit              *PublicAccessCredit `json:"public_credit,omitempty"`
}

type openAccessCheckoutResponse struct {
	OrderID        string `json:"order_id,omitempty"`
	CheckoutID     string `json:"checkout_id,omitempty"`
	InlineCheckout bool   `json:"inline_checkout,omitempty"`
	CheckoutURL    string `json:"checkout_url"`
}

func (server *Server) createArticlePurchaseCheckout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if server.rejectLegacyCheckout(w) {
		return
	}
	if server.rejectClosedPurchase(w, r) {
		return
	}
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication == nil || publication.Status != StatusPublished || publication.EffectiveAccess(time.Now().UTC()) != AccessMembers {
		http.NotFound(w, r)
		return
	}
	user, _ := server.sessions.Current(r)
	if user == nil || strings.TrimSpace(user.PersonID) == "" {
		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			http.Error(w, "Sign in again to continue checkout.", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape("/p/"+publication.Slug), http.StatusSeeOther)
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
	requestID := strings.TrimSpace(r.FormValue("request_id"))
	provider := strings.ToLower(strings.TrimSpace(r.FormValue("payment_provider")))
	expiresAt, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(r.FormValue("quote_expires_at")))
	if !validTipID(requestID) || (provider != "stripe" && provider != "opennode") || parseErr != nil ||
		!expiresAt.After(time.Now().UTC()) || expiresAt.After(time.Now().UTC().Add(commerceQuoteMaxFuture)) {
		http.Error(w, "This checkout is invalid or expired. Reload the article and try again.", http.StatusBadRequest)
		return
	}
	articleURL := strings.TrimRight(server.config.BaseURL, "/") + "/p/" + url.PathEscape(publication.Slug)
	if r.FormValue("checkout_flow") == "focused" {
		ready, err := server.store.HasPaidAccess(r.Context(), user.PersonID, publication.ID, time.Now())
		if err != nil {
			server.internalError(w, err)
			return
		}
		if ready {
			redirectCheckout(w, r, articleURL)
			return
		}
	}
	payload := openAccessCheckoutRequest{
		RequestID: requestID, ProductCode: openAccessArticleProduct, ResourceID: publication.ID,
		PersonID: user.PersonID, AmountCents: DefaultArticleUnlockCents, Currency: "USD",
		PaymentProvider: provider, QuoteExpiresAt: expiresAt.UTC(),
		SuccessURL: articleURL + "?notice=" + url.QueryEscape("Payment received. This article will unlock after settlement."), CancelURL: articleURL,
	}
	campaign, err := server.store.OpenAccessCampaign(r.Context(), publication.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		server.internalError(w, err)
		return
	}
	if campaign != nil && campaign.State == OpenAccessFunding {
		payload.AmountCents = campaign.ArticlePriceCents
		payload.ContributionPublicationID = publication.ID
	}
	if r.FormValue("checkout_flow") == "focused" {
		payload.SuccessURL = checkoutCompletionURL(server.config.BaseURL, "/p/"+publication.Slug, publication.Slug)
		payload.CancelURL = strings.TrimRight(server.config.BaseURL, "/") + "/checkout?article=" + url.QueryEscape(publication.Slug)
	}
	if server.config.DemoMode {
		now := time.Now().UTC()
		if payload.ContributionPublicationID != "" {
			_, _, err = server.store.ApplyOpenAccessEvent(r.Context(), OpenAccessContributionEvent{
				EventID: "demo-" + requestID, PublicationID: publication.ID, Kind: OpenAccessSettled,
				Source: OpenAccessArticleUnlock, SourceReference: "demo-" + requestID, PersonID: user.PersonID,
				AmountCents: payload.AmountCents, OccurredAt: now,
			})
		} else {
			err = server.store.ApplyArticlePurchaseEvent(r.Context(), ArticlePurchaseCommerceEvent{
				EventID: "demo-" + requestID, Kind: OpenAccessSettled, ProductCode: openAccessArticleProduct,
				PublicationID: publication.ID, SourceReference: "demo-" + requestID, PersonID: user.PersonID,
				AmountCents: payload.AmountCents, OccurredAt: now,
			})
		}
		if err != nil {
			server.internalError(w, err)
			return
		}
		if r.FormValue("checkout_flow") == "focused" {
			redirectCheckout(w, r, payload.SuccessURL)
			return
		}
		http.Redirect(w, r, articleURL+"?notice="+url.QueryEscape("Demo article access activated."), http.StatusSeeOther)
		return
	}
	if strings.TrimSpace(server.config.CommerceCheckoutEndpoint) == "" || strings.TrimSpace(server.config.CommerceToken) == "" {
		http.Error(w, "Checkout is not configured.", http.StatusServiceUnavailable)
		return
	}
	var checkout openAccessCheckoutResponse
	if err := server.commerceAPI(r, payload, &checkout); err != nil {
		server.logger.Printf("create article checkout: %v", err)
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	checkoutURL, err := url.Parse(strings.TrimSpace(checkout.CheckoutURL))
	if err != nil || !checkoutURL.IsAbs() || (checkoutURL.Scheme != "https" && checkoutURL.Scheme != "http") || checkoutURL.Host == "" {
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	server.recordFunnelCheckout(r, payload, checkout)
	if checkout.InlineCheckout && server.finishReaderCheckout(w, r, requestID, provider, "/p/"+publication.Slug) {
		return
	}
	redirectCheckout(w, r, checkoutURL.String())
}

// openAccessFulfillmentPayload is sent only by bitcoin++ shared commerce after
// provider settlement or reversal has been verified. Browser redirects never
// carry enough authority to unlock an article.
type openAccessFulfillmentPayload struct {
	CheckoutID                string              `json:"checkout_id,omitempty"`
	GiftLinkID                string              `json:"gift_link_id,omitempty"`
	GiftQuantity              int                 `json:"gift_quantity,omitempty"`
	GiftIncludeBuyer          bool                `json:"gift_include_buyer,omitempty"`
	AccessAction              string              `json:"access_action,omitempty"`
	EventID                   string              `json:"event_id"`
	EventKind                 OpenAccessEventKind `json:"event_kind"`
	ProductCode               string              `json:"product_code"`
	ResourceID                string              `json:"resource_id,omitempty"`
	ContributionPublicationID string              `json:"contribution_publication_id,omitempty"`
	SourceReference           string              `json:"source_reference"`
	OrderPublicID             string              `json:"order_public_id"`
	PersonID                  string              `json:"person_id"`
	BuyerEmail                string              `json:"buyer_email"`
	Description               string              `json:"description"`
	Provider                  string              `json:"provider"`
	ProviderReference         string              `json:"provider_reference"`
	MerchantName              string              `json:"merchant_name"`
	AmountCents               int64               `json:"amount_cents"`
	TaxCents                  int64               `json:"tax_cents"`
	SettledSats               int64               `json:"settled_sats,omitempty"`
	Currency                  string              `json:"currency"`
	ReversesEventID           string              `json:"reverses_event_id,omitempty"`
	AdjustmentReference       string              `json:"adjustment_reference,omitempty"`
	AdjustmentAmountCents     int64               `json:"adjustment_amount_cents,omitempty"`
	AdjustmentAmountSatoshis  int64               `json:"adjustment_amount_satoshis,omitempty"`
	AdjustmentReason          string              `json:"adjustment_reason,omitempty"`
	PublicCredit              *PublicAccessCredit `json:"public_credit,omitempty"`
	OccurredAt                time.Time           `json:"occurred_at"`
	QuotedAt                  time.Time           `json:"quoted_at"`
	AccessStartsAt            time.Time           `json:"access_starts_at,omitempty"`
	AccessEndsAt              time.Time           `json:"access_ends_at,omitempty"`
}

func (server *Server) createOpenAccessCheckout(w http.ResponseWriter, r *http.Request) {
	if server.rejectLegacyCheckout(w) {
		return
	}
	if server.rejectClosedPurchase(w, r) {
		return
	}
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication == nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	campaign, err := server.store.OpenAccessCampaign(r.Context(), publication.ID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		server.internalError(w, err)
		return
	}
	if campaign.State != OpenAccessFunding || publication.EffectiveAccess(time.Now().UTC()) != AccessMembers {
		http.Error(w, "This article is already open or is no longer accepting contributions.", http.StatusConflict)
		return
	}
	user, _ := server.sessions.Current(r)
	if user == nil {
		returnTo := "/p/" + url.PathEscape(publication.Slug)
		http.Redirect(w, r, "/auth/login?return_to="+url.QueryEscape(returnTo), http.StatusSeeOther)
		return
	}
	if strings.TrimSpace(user.PersonID) == "" {
		http.Error(w, "Reconnect your bitcoin++ account before starting checkout.", http.StatusForbidden)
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
	requestID := strings.TrimSpace(r.FormValue("request_id"))
	if !validTipID(requestID) {
		http.Error(w, "invalid checkout request", http.StatusBadRequest)
		return
	}
	paymentProvider := strings.ToLower(strings.TrimSpace(r.FormValue("payment_provider")))
	if paymentProvider != "stripe" && paymentProvider != "opennode" {
		http.Error(w, "Choose card or Lightning.", http.StatusBadRequest)
		return
	}
	quoteExpiresAt, err := time.Parse(time.RFC3339, strings.TrimSpace(r.FormValue("quote_expires_at")))
	if err != nil || !quoteExpiresAt.After(time.Now().UTC()) || quoteExpiresAt.After(time.Now().UTC().Add(commerceQuoteMaxFuture)) {
		http.Error(w, "This checkout has expired. Reload the article and try again.", http.StatusConflict)
		return
	}
	productCode, amountCents, resourceID, err := openAccessCheckoutSelection(r.FormValue("kind"), publication, campaign)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var publicCredit *PublicAccessCredit
	if r.FormValue("public_attribution") == "yes" {
		if strings.TrimSpace(user.PersonID) == "" || strings.TrimSpace(user.Name) == "" {
			http.Error(w, "Your bitcoin++ profile needs a public display name before it can be credited.", http.StatusBadRequest)
			return
		}
		publicCredit = &PublicAccessCredit{
			PersonID: user.PersonID, PublicID: user.PublicID, Name: strings.TrimSpace(user.Name), ProfileURL: user.ProfileURL,
		}
	}
	articleURL := strings.TrimRight(server.config.BaseURL, "/") + "/p/" + url.PathEscape(publication.Slug)
	payload := openAccessCheckoutRequest{
		RequestID: requestID, ProductCode: productCode, ResourceID: resourceID,
		ContributionPublicationID: publication.ID, PersonID: user.PersonID,
		AmountCents: amountCents, Currency: "USD", PaymentProvider: paymentProvider, QuoteExpiresAt: quoteExpiresAt.UTC(), PublicCredit: publicCredit,
		SuccessURL: articleURL + "?notice=" + url.QueryEscape("Payment received. Public-access progress will update after settlement."),
		CancelURL:  articleURL,
	}
	if server.config.DemoMode {
		source, _ := openAccessSourceForProduct(productCode)
		accessStartsAt, accessEndsAt := time.Time{}, time.Time{}
		if source == OpenAccessAnnualMembership {
			accessStartsAt = time.Now().UTC()
			accessEndsAt = accessStartsAt.AddDate(1, 0, 0)
		}
		_, unlocked, applyErr := server.store.ApplyOpenAccessEvent(r.Context(), OpenAccessContributionEvent{
			EventID: "demo-" + requestID, PublicationID: publication.ID, Kind: OpenAccessSettled,
			Source: source, SourceReference: "demo-" + requestID, PersonID: user.PersonID,
			AmountCents: amountCents, PublicCredit: publicCredit, OccurredAt: time.Now().UTC(),
			AccessStartsAt: accessStartsAt, AccessEndsAt: accessEndsAt,
		})
		if applyErr != nil {
			server.openAccessError(w, applyErr)
			return
		}
		notice := "Demo payment settled."
		if unlocked {
			notice = "Funding target reached. This article is now open to everyone."
		}
		http.Redirect(w, r, articleURL+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
		return
	}
	if strings.TrimSpace(server.config.CommerceCheckoutEndpoint) == "" || strings.TrimSpace(server.config.CommerceToken) == "" {
		http.Error(w, "Checkout is not configured.", http.StatusServiceUnavailable)
		return
	}
	var checkout openAccessCheckoutResponse
	if err := server.commerceAPI(r, payload, &checkout); err != nil {
		server.logger.Printf("create open-access checkout: %v", err)
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	checkoutURL, err := url.Parse(strings.TrimSpace(checkout.CheckoutURL))
	if err != nil || !checkoutURL.IsAbs() || (checkoutURL.Scheme != "https" && checkoutURL.Scheme != "http") || checkoutURL.Host == "" {
		server.logger.Printf("create open-access checkout: shared commerce returned an invalid URL")
		http.Error(w, "Checkout is temporarily unavailable.", http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, checkoutURL.String(), http.StatusSeeOther)
}

func openAccessCheckoutSelection(kind string, publication *Publication, campaign *OpenAccessCampaign) (string, int64, string, error) {
	switch strings.TrimSpace(kind) {
	case string(OpenAccessAnnualMembership):
		return openAccessAnnualProduct, AnnualMembershipCents, "", nil
	case string(OpenAccessArticleUnlock):
		return openAccessArticleProduct, campaign.ArticlePriceCents, publication.ID, nil
	case string(OpenAccessDirectFunding):
		if campaign.RemainingCents() <= 0 {
			return "", 0, "", ErrOpenAccessLocked
		}
		return openAccessReleaseProduct, campaign.RemainingCents(), publication.ID, nil
	default:
		return "", 0, "", errors.New("choose an annual membership, article unlock, or full public release")
	}
}

func (server *Server) commerceAPI(r *http.Request, input openAccessCheckoutRequest, output *openAccessCheckoutResponse) error {
	body, err := json.Marshal(input)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, server.config.CommerceCheckoutEndpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+server.config.CommerceToken)
	request.Header.Set("Idempotency-Key", input.RequestID)
	client := *server.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
		return fmt.Errorf("btcpp.dev returned %s", response.Status)
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if err := decoder.Decode(output); err != nil {
		return err
	}
	return ensureJSONEnd(decoder)
}

func (server *Server) openAccessFulfillment(w http.ResponseWriter, r *http.Request) {
	if !constantTimeBearer(r.Header.Get("Authorization"), server.config.CommerceFulfillmentToken) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="insider-commerce"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeJSONError(w, "fulfillment event must be JSON", http.StatusUnsupportedMediaType)
		return
	}
	var payload openAccessFulfillmentPayload
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil || ensureJSONEnd(decoder) != nil {
		writeJSONError(w, "invalid fulfillment event", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(r.Header.Get("Idempotency-Key")) != payload.EventID {
		writeJSONError(w, "fulfillment idempotency key does not match the event", http.StatusBadRequest)
		return
	}
	if payload.ProductCode == tipFundingProduct {
		server.fulfillTipFunding(w, r, payload)
		return
	}
	if payload.CheckoutID != "" && !lifecycleUUID.MatchString(payload.CheckoutID) {
		writeJSONError(w, "invalid subscription checkout reference", http.StatusBadRequest)
		return
	}
	if !strings.EqualFold(strings.TrimSpace(payload.Currency), "USD") {
		writeJSONError(w, "unsupported fulfillment product or currency", http.StatusBadRequest)
		return
	}
	if payload.AmountCents <= 0 || payload.TaxCents < 0 || payload.TaxCents >= payload.AmountCents {
		writeJSONError(w, "settlement total or tax is invalid", http.StatusBadRequest)
		return
	}
	if payload.EventKind == OpenAccessReversed {
		membership := payload.ProductCode == openAccessAnnualProduct || payload.ProductCode == monthlyMembershipProduct
		if (payload.ContributionPublicationID == "" || payload.ProductCode == giftReadsProduct || membership) && (payload.AccessAction != "retain" && payload.AccessAction != "revoke") {
			writeJSONError(w, "refund requires a reviewed access action", http.StatusBadRequest)
			return
		}
		if payload.ContributionPublicationID != "" && payload.ProductCode != giftReadsProduct && !membership && payload.AccessAction != "" {
			writeJSONError(w, "funding reversal access decisions require separate review", http.StatusBadRequest)
			return
		}
		if payload.AdjustmentAmountSatoshis < 0 || payload.AdjustmentAmountSatoshis > 2_100_000_000_000_000 ||
			(payload.AdjustmentAmountSatoshis > 0 && (payload.Provider != "opennode" || (payload.SettledSats > 0 && payload.AdjustmentAmountSatoshis > payload.SettledSats))) {
			writeJSONError(w, "Bitcoin refund adjustment facts are invalid", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(payload.AdjustmentReference) == "" || payload.AdjustmentAmountCents < 0 ||
			(payload.AdjustmentAmountCents == 0 && (payload.AdjustmentAmountSatoshis <= 0 || payload.SettledSats <= 0)) ||
			payload.AdjustmentAmountCents > payload.AmountCents || strings.TrimSpace(payload.ReversesEventID) == "" {
			writeJSONError(w, "refund adjustment facts are invalid", http.StatusBadRequest)
			return
		}
	} else if payload.AccessAction != "" || payload.AdjustmentReference != "" || payload.AdjustmentAmountCents != 0 || payload.AdjustmentAmountSatoshis != 0 || payload.AdjustmentReason != "" {
		writeJSONError(w, "settlement cannot contain refund adjustment facts", http.StatusBadRequest)
		return
	}
	if payload.ProductCode == giftReadsProduct {
		server.fulfillGiftPurchase(w, r, payload)
		return
	}
	if payload.GiftLinkID != "" || payload.GiftQuantity != 0 || payload.GiftIncludeBuyer {
		writeJSONError(w, "gift details require a gift purchase", http.StatusBadRequest)
		return
	}
	if payload.ContributionPublicationID == "" && (payload.ProductCode == openAccessAnnualProduct || payload.ProductCode == monthlyMembershipProduct) {
		err := server.store.ApplyMembershipEvent(r.Context(), MembershipCommerceEvent{
			AccessAction: payload.AccessAction,
			EventID:      payload.EventID, Kind: payload.EventKind, ProductCode: payload.ProductCode,
			SourceReference: payload.SourceReference, PersonID: payload.PersonID, AmountCents: payload.AmountCents - payload.TaxCents,
			ReversesEventID: payload.ReversesEventID, OccurredAt: payload.OccurredAt,
			AccessStartsAt: payload.AccessStartsAt, AccessEndsAt: payload.AccessEndsAt,
		})
		if err != nil {
			server.openAccessJSONError(w, err)
			return
		}
		if payload.EventKind == OpenAccessSettled {
			if err := server.saveAndSendReceipt(r, payload); err != nil {
				server.openAccessJSONError(w, err)
				return
			}
		} else if err := server.saveAndSendReceiptAdjustment(r, payload); err != nil {
			server.openAccessJSONError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "membership": true})
		return
	}
	if payload.ContributionPublicationID == "" && payload.ProductCode == openAccessArticleProduct {
		err := server.store.ApplyArticlePurchaseEvent(r.Context(), ArticlePurchaseCommerceEvent{
			AccessAction: payload.AccessAction,
			EventID:      payload.EventID, Kind: payload.EventKind, ProductCode: payload.ProductCode,
			PublicationID: payload.ResourceID, SourceReference: payload.SourceReference, PersonID: payload.PersonID,
			AmountCents: payload.AmountCents, ReversesEventID: payload.ReversesEventID, OccurredAt: payload.OccurredAt,
		})
		if err != nil {
			server.openAccessJSONError(w, err)
			return
		}
		if payload.EventKind == OpenAccessSettled {
			if err := server.saveAndSendReceipt(r, payload); err != nil {
				server.openAccessJSONError(w, err)
				return
			}
		} else if err := server.saveAndSendReceiptAdjustment(r, payload); err != nil {
			server.openAccessJSONError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "article_access": true})
		return
	}
	source, err := openAccessSourceForProduct(payload.ProductCode)
	if err != nil {
		writeJSONError(w, "unsupported fulfillment product or currency", http.StatusBadRequest)
		return
	}
	if (!source.membership() && payload.ResourceID != payload.ContributionPublicationID) || (source.membership() && payload.ResourceID != "") {
		writeJSONError(w, "fulfillment resource does not match its contribution article", http.StatusBadRequest)
		return
	}
	event := OpenAccessContributionEvent{
		AccessAction: payload.AccessAction,
		EventID:      payload.EventID, PublicationID: payload.ContributionPublicationID,
		Kind: payload.EventKind, Source: source, SourceReference: payload.SourceReference,
		PersonID: payload.PersonID, AmountCents: payload.AmountCents, ReversesEventID: payload.ReversesEventID,
		PublicCredit: payload.PublicCredit, OccurredAt: payload.OccurredAt,
		AccessStartsAt: payload.AccessStartsAt, AccessEndsAt: payload.AccessEndsAt,
	}
	if source.membership() {
		// Tax is collected for the tax authority, not the article's goal.
		event.AmountCents = payload.AmountCents - payload.TaxCents
		if payload.EventKind == OpenAccessReversed {
			if payload.AdjustmentAmountCents > 0 {
				event.AmountCents = giftRefundContribution(payload.AdjustmentAmountCents, event.AmountCents, payload.AmountCents)
			} else {
				event.AmountCents = giftRefundContribution(payload.AdjustmentAmountSatoshis, event.AmountCents, payload.SettledSats)
			}
		}
	}
	campaign, unlocked, err := server.store.ApplyOpenAccessEvent(r.Context(), event)
	if err != nil {
		server.openAccessJSONError(w, err)
		return
	}
	if payload.EventKind == OpenAccessSettled {
		if err := server.saveAndSendReceipt(r, payload); err != nil {
			server.openAccessJSONError(w, err)
			return
		}
	} else if err := server.saveAndSendReceiptAdjustment(r, payload); err != nil {
		server.openAccessJSONError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"accepted": true, "unlocked": unlocked, "campaign_state": campaign.State,
		"funded_cents": campaign.FundedCents, "target_cents": campaign.TargetCents,
	})
}

func openAccessSourceForProduct(productCode string) (OpenAccessContributionSource, error) {
	switch strings.TrimSpace(productCode) {
	case openAccessAnnualProduct:
		return OpenAccessAnnualMembership, nil
	case monthlyMembershipProduct:
		return OpenAccessMonthlyMembership, nil
	case openAccessArticleProduct:
		return OpenAccessArticleUnlock, nil
	case openAccessReleaseProduct:
		return OpenAccessDirectFunding, nil
	default:
		return "", errors.New("unsupported product")
	}
}

func constantTimeBearer(header, secret string) bool {
	secret = strings.TrimSpace(secret)
	provided := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(header), "Bearer "))
	if secret == "" || !strings.HasPrefix(strings.TrimSpace(header), "Bearer ") || len(provided) != len(secret) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) == 1
}

func (server *Server) configureOpenAccessCampaign(w http.ResponseWriter, r *http.Request) {
	if server.requireEditor(w, r) == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	publicationID := r.PathValue("id")
	publication, err := server.store.GetByID(r.Context(), publicationID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid campaign configuration", http.StatusBadRequest)
		return
	}
	if r.FormValue("action") == "disable" {
		err = server.store.ConfigureOpenAccessCampaign(r.Context(), publicationID, nil)
	} else {
		productionCost, parseErr := parseUSDCents(r.FormValue("production_cost"))
		if strings.TrimSpace(r.FormValue("production_cost")) == "" {
			productionCost, parseErr = 0, nil
		}
		if parseErr != nil {
			server.redirectOpenAccessEditor(w, r, publication, "Production cost must be a dollar amount.")
			return
		}
		campaign, campaignErr := NewOpenAccessCampaign(publicationID, DefaultArticleUnlockCents, productionCost)
		if campaignErr != nil {
			server.redirectOpenAccessEditor(w, r, publication, campaignErr.Error())
			return
		}
		err = server.store.ConfigureOpenAccessCampaign(r.Context(), publicationID, campaign)
	}
	if err != nil {
		server.redirectOpenAccessEditor(w, r, publication, err.Error())
		return
	}
	server.redirectOpenAccessEditor(w, r, publication, "Public-access funding settings saved.")
}

func parseUSDCents(value string) (int64, error) {
	value = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), "$"))
	if value == "" || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") {
		return 0, errors.New("invalid dollar amount")
	}
	parts := strings.Split(value, ".")
	if len(parts) > 2 || parts[0] == "" || len(parts) == 2 && len(parts[1]) > 2 {
		return 0, errors.New("invalid dollar amount")
	}
	dollars, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, errors.New("invalid dollar amount")
	}
	cents := int64(0)
	if len(parts) == 2 && parts[1] != "" {
		fraction := parts[1]
		if len(fraction) == 1 {
			fraction += "0"
		}
		cents, err = strconv.ParseInt(fraction, 10, 64)
		if err != nil {
			return 0, errors.New("invalid dollar amount")
		}
	}
	if dollars > MaximumOpenAccessAmountCents/100 || dollars*100 > MaximumOpenAccessAmountCents-cents {
		return 0, errors.New("dollar amount is too large")
	}
	return dollars*100 + cents, nil
}

func (server *Server) redirectOpenAccessEditor(w http.ResponseWriter, r *http.Request, publication *Publication, notice string) {
	destination := "/studio/articles/" + url.PathEscape(publication.ID) + "/edit?notice=" + url.QueryEscape(notice)
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

func (server *Server) openAccessError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "Open-access campaign not found.", http.StatusNotFound)
		return
	}
	if errors.Is(err, ErrOpenAccessLocked) || errors.Is(err, ErrOpenAccessConflict) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	server.internalError(w, err)
}

func (server *Server) openAccessJSONError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		writeJSONError(w, "open-access campaign not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, ErrOpenAccessLocked) || errors.Is(err, ErrOpenAccessConflict) {
		writeJSONError(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSONError(w, err.Error(), http.StatusBadRequest)
}
