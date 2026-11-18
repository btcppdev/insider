package insider

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"
)

type apiCancellationRequest struct {
	CheckoutID  string    `json:"checkout_id"`
	ProductCode string    `json:"product_code"`
	Revision    int64     `json:"revision"`
	PeriodEnd   time.Time `json:"period_end"`
}

type apiSubscriptionBilling struct {
	Plan              string                  `json:"plan"`
	State             string                  `json:"state"`
	CancelAtPeriodEnd bool                    `json:"cancel_at_period_end"`
	PeriodEnd         time.Time               `json:"period_end"`
	RenewsAt          *time.Time              `json:"renews_at"`
	CanCancel         bool                    `json:"can_cancel"`
	Cancellation      *apiCancellationRequest `json:"cancellation,omitempty"`
}

func subscriberAPIQuery(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.RawQuery != "" {
		apiError(w, 400, "invalid_filter", "This endpoint does not accept query parameters; the account comes from the token.")
		return false
	}
	return true
}

func (s *Server) subscriberAPIError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, errPreferenceOwner):
		apiError(w, 404, "not_found", "No subscriber record is linked to this account.")
	case errors.Is(err, ErrAccountDeleted):
		apiError(w, 401, "account_unavailable", "This account is unavailable.")
	case errors.Is(err, errPreferenceConflict):
		apiError(w, 412, "version_conflict", "Your preferences changed. Fetch them again before saving.")
	case errors.Is(err, ErrServiceClosed):
		apiError(w, 409, "service_closed", err.Error())
	default:
		s.logger.Printf("subscriber API storage error: %v", err)
		apiError(w, 500, "internal_error", "Unable to load or save account information.")
	}
}

// Join overlapping and adjacent grants without bridging a gap in access.
// A nil end with active=true means there is no scheduled expiry.
func membershipCoverage(grants []*AccessGrant, now time.Time, paidOnly bool) (active bool, until *time.Time) {
	ordered := append([]*AccessGrant(nil), grants...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].StartsAt.Before(ordered[j].StartsAt) })
	for _, g := range ordered {
		if g.RevokedAt != nil || g.Benefit != BenefitMembership || (paidOnly && g.SourceKind != AccessSourceCommerce && g.SourceKind != AccessSourceLegacyImport) {
			continue
		}
		if g.EndsAt != nil && !g.EndsAt.After(now) {
			continue
		}
		if !active {
			if g.StartsAt.After(now) {
				continue
			}
			active = true
		} else if until != nil && g.StartsAt.After(*until) {
			break
		}
		if g.EndsAt == nil {
			return true, nil
		}
		if until == nil || g.EndsAt.After(*until) {
			at := g.EndsAt.UTC()
			until = &at
		}
	}
	return
}

func (s *Server) apiSubscription(w http.ResponseWriter, r *http.Request, user *User) {
	if !subscriberAPIQuery(w, r) {
		return
	}
	now := time.Now().UTC()
	grants, err := s.store.MembershipGrantsByPerson(r.Context(), user.PersonID)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	active, err := s.store.HasMembershipAccess(r.Context(), user.PersonID, now)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	_, until := membershipCoverage(grants, now, false)
	_, paidThrough := membershipCoverage(grants, now, true)
	if !active {
		until = nil
	}
	basis := []string{}
	seen := map[string]bool{}
	for _, g := range grants {
		if active && g.activeAt(now) && !seen[g.PolicyKey] {
			basis = append(basis, g.PolicyKey)
			seen[g.PolicyKey] = true
		}
	}
	sort.Strings(basis)
	receipts, err := s.store.ReceiptsByPerson(r.Context(), user.PersonID)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	plans := []string{}
	seenPlans := map[string]bool{}
	for _, receipt := range receipts {
		plan := ""
		switch receipt.ProductCode {
		case monthlyMembershipProduct:
			plan = "monthly"
		case openAccessAnnualProduct:
			plan = "annual"
		}
		if plan == "" || seenPlans[plan] {
			continue
		}
		for _, grant := range grants {
			if active && grant.activeAt(now) && grant.SourceKind == AccessSourceCommerce && grant.SourceReference == receipt.SourceReference {
				plans = append(plans, plan)
				seenPlans[plan] = true
				break
			}
		}
	}
	sort.Strings(plans)
	subscriber, err := s.store.SubscriberByPersonID(r.Context(), user.PersonID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		s.subscriberAPIError(w, err)
		return
	}
	tier := "none"
	if subscriber != nil && subscriberActivePreferenceSet(subscriber.Preferences) {
		tier = "free"
	}
	if active {
		tier = "paid"
	}
	var billing *apiSubscriptionBilling
	billingAvailability := "not_configured"
	if s.config.CommerceManagementEndpoint != "" && s.config.CommerceToken != "" {
		status, message := s.loadAccountBilling(r.Context(), user.PersonID)
		switch {
		case message != "":
			billingAvailability = "unavailable"
		case status == nil:
			billingAvailability = "none"
		default:
			billingAvailability = "available"
			end := time.Unix(status.Subscription.PeriodEnd, 0).UTC()
			plan := "annual"
			if status.ProductCode == monthlyMembershipProduct {
				plan = "monthly"
			}
			billing = &apiSubscriptionBilling{Plan: plan, State: status.Subscription.State, CancelAtPeriodEnd: status.Subscription.CancelAtPeriodEnd, PeriodEnd: end, CanCancel: status.CanCancel}
			if !status.Subscription.CancelAtPeriodEnd && status.Subscription.State == "active" {
				billing.RenewsAt = &end
			}
			if status.CanCancel {
				billing.Cancellation = &apiCancellationRequest{status.CheckoutID, status.ProductCode, status.Revision, end}
			}
		}
	}
	apiJSON(w, 200, map[string]any{
		"account_id": user.PersonID, "as_of": now, "tier": tier,
		"access":               map[string]any{"active": active, "ends_at": until, "paid_through": paidThrough, "basis": basis, "plans": plans},
		"billing_availability": billingAvailability, "billing": billing,
		"links": map[string]string{"account": "/account", "preferences": "/api/v1/me/preferences", "receipts": "/api/v1/me/receipts"},
	})
}

func validAPIRequestUUID(value string) bool {
	if len(value) != 36 || value[8] != '-' || value[13] != '-' || value[18] != '-' || value[23] != '-' {
		return false
	}
	decoded, err := hex.DecodeString(strings.ReplaceAll(value, "-", ""))
	return err == nil && len(decoded) == 16
}

func (s *Server) apiCancelSubscription(w http.ResponseWriter, r *http.Request, user *User) {
	if !subscriberAPIQuery(w, r) {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if !validAPIRequestUUID(key) {
		apiError(w, 422, "idempotency_key_required", "Send a UUID in Idempotency-Key and reuse it when retrying this cancellation.")
		return
	}
	var request apiCancellationRequest
	if !apiDecode(w, r, &request) {
		return
	}
	if !validAPIRequestUUID(request.CheckoutID) || request.Revision < 1 || request.PeriodEnd.IsZero() || request.PeriodEnd.Nanosecond() != 0 ||
		(request.ProductCode != monthlyMembershipProduct && request.ProductCode != openAccessAnnualProduct) {
		apiError(w, 422, "invalid_cancellation", "Send the cancellation fields from your subscription response.")
		return
	}
	if s.config.CommerceManagementEndpoint == "" || s.config.CommerceToken == "" {
		apiError(w, 503, "billing_unavailable", "Subscription management is unavailable.")
		return
	}
	// Keep the reviewed instruction unchanged on retries. Shared commerce checks
	// ownership, version and period under its lock, and durably deduplicates the key.
	in := billingRequest{PersonID: user.PersonID, CheckoutID: request.CheckoutID, ProductCode: request.ProductCode, RequestID: key, Revision: request.Revision, PeriodEnd: request.PeriodEnd.Unix()}
	var result struct {
		RequestID string `json:"request_id"`
		State     string `json:"state"`
	}
	status, err := s.billingAPI(r.Context(), "cancel", in, &result)
	if err != nil {
		switch status {
		case 404:
			apiError(w, 404, "subscription_not_found", "The subscription was not found for this account.")
		case 400, 409, 422:
			apiError(w, 409, "subscription_changed", "The cancellation could not be verified. Fetch your subscription before making a new request.")
		default:
			apiError(w, 503, "cancellation_unconfirmed", "Cancellation could not be confirmed. Retry the same body and Idempotency-Key.")
		}
		return
	}
	valid := result.RequestID == key && ((result.State == "confirmed" && status == 200) || result.State == "pending" || result.State == "review")
	if !valid {
		apiError(w, 503, "cancellation_unconfirmed", "Cancellation could not be confirmed. Retry the same body and Idempotency-Key.")
		return
	}
	responseStatus := 200
	if result.State == "pending" {
		responseStatus = 202
	}
	apiJSON(w, responseStatus, map[string]any{"request_id": key, "state": result.State, "confirmed": result.State == "confirmed", "retryable": result.State == "pending", "support_required": result.State == "review", "subscription": "/api/v1/me/subscription"})
}

type apiPreferenceView struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Status       SubscriptionStatus `json:"status"`
	DeliveryMode DeliveryMode       `json:"delivery_mode"`
	AllowsDigest bool               `json:"allows_digest"`
}
type apiPreferencesView struct {
	Version     string              `json:"version"`
	PausedUntil *time.Time          `json:"paused_until"`
	Paused      bool                `json:"paused"`
	Streams     []apiPreferenceView `json:"streams"`
}

func apiPreferencesJSON(w http.ResponseWriter, subscriber *Subscriber) {
	view := apiPreferencesView{Version: subscriberPreferenceVersion(subscriber), PausedUntil: subscriber.PausedUntil, Streams: []apiPreferenceView{}}
	view.Paused = subscriber.PausedUntil != nil && subscriber.PausedUntil.After(time.Now())
	for _, definition := range NewsletterStreams() {
		index := subscriberPreferenceIndex(subscriber, definition.ID)
		if index < 0 {
			continue
		}
		p := subscriber.Preferences[index]
		view.Streams = append(view.Streams, apiPreferenceView{p.Stream, definition.Name, p.Status, p.DeliveryMode, definition.AllowDigest})
	}
	w.Header().Set("ETag", `"`+view.Version+`"`)
	apiJSON(w, 200, view)
}

func (s *Server) apiPreferences(w http.ResponseWriter, r *http.Request, user *User) {
	if !subscriberAPIQuery(w, r) {
		return
	}
	subscriber, err := s.store.SubscriberByPersonID(r.Context(), user.PersonID)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	apiPreferencesJSON(w, subscriber)
}

func (s *Server) apiUpdatePreferences(w http.ResponseWriter, r *http.Request, user *User) {
	if !subscriberAPIQuery(w, r) {
		return
	}
	subscriber, err := s.store.SubscriberByPersonID(r.Context(), user.PersonID)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	version := subscriberPreferenceVersion(subscriber)
	if r.Header.Get("If-Match") == "" {
		apiError(w, 428, "version_required", "Send the preferences ETag in If-Match.")
		return
	}
	if r.Header.Get("If-Match") != `"`+version+`"` {
		s.subscriberAPIError(w, errPreferenceConflict)
		return
	}
	var request struct {
		Streams []struct {
			ID           string        `json:"id"`
			Subscribed   *bool         `json:"subscribed"`
			DeliveryMode *DeliveryMode `json:"delivery_mode"`
		} `json:"streams"`
		UnsubscribeAll *bool           `json:"unsubscribe_all"`
		PausedUntil    json.RawMessage `json:"paused_until"`
	}
	if !apiDecode(w, r, &request) {
		return
	}
	all := request.UnsubscribeAll != nil && *request.UnsubscribeAll
	if all && (len(request.Streams) > 0 || len(request.PausedUntil) > 0) {
		apiInvalid(w, errors.New("unsubscribe_all cannot be combined with other changes"))
		return
	}
	if !all && len(request.Streams) == 0 && len(request.PausedUntil) == 0 {
		apiInvalid(w, errors.New("provide a stream change, paused_until or unsubscribe_all: true"))
		return
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	seen := map[string]bool{}
	for _, change := range request.Streams {
		index := subscriberPreferenceIndex(subscriber, change.ID)
		if index < 0 || seen[change.ID] || (change.Subscribed == nil && change.DeliveryMode == nil) {
			apiInvalid(w, errors.New("each stream needs a unique supported id and an explicit choice"))
			return
		}
		seen[change.ID] = true
		if change.Subscribed != nil {
			preferences[index].Status = SubscriptionUnsubscribed
			if *change.Subscribed {
				preferences[index].Status = SubscriptionSubscribed
			}
		}
		if change.DeliveryMode != nil {
			preferences[index].DeliveryMode = *change.DeliveryMode
		}
		if err := preferences[index].Validate(); err != nil {
			apiInvalid(w, err)
			return
		}
	}
	pause := subscriber.PausedUntil
	now := time.Now().UTC()
	if all {
		pause = nil
		for i := range preferences {
			// Explicitly opt out even unselected streams: a later directory
			// import must not revive an older central subscription.
			preferences[i].Status = SubscriptionUnsubscribed
		}
	} else if len(request.PausedUntil) > 0 {
		if bytes.Equal(bytes.TrimSpace(request.PausedUntil), []byte("null")) {
			pause = nil
		} else {
			var until time.Time
			if json.Unmarshal(request.PausedUntil, &until) != nil || !until.After(now) || until.After(now.AddDate(1, 0, 0)) {
				apiInvalid(w, errors.New("paused_until must be null or a future RFC 3339 timestamp within one year"))
				return
			}
			until = until.UTC()
			pause = &until
		}
	}
	if err := s.store.SaveSubscriberPreferencesVersioned(r.Context(), user.PersonID, subscriber.ID, version, preferences, pause, "subscriber-api", now); err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	select {
	case s.transactionalWake <- struct{}{}:
	default:
	}
	subscriber, err = s.store.SubscriberByPersonID(r.Context(), user.PersonID)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	apiPreferencesJSON(w, subscriber)
}

type apiReceiptAdjustment struct {
	Number         string    `json:"number"`
	AmountCents    int64     `json:"amount_cents"`
	AmountSatoshis int64     `json:"amount_satoshis"`
	Currency       string    `json:"currency"`
	Reason         string    `json:"reason"`
	AdjustedAt     time.Time `json:"adjusted_at"`
}
type apiReceipt struct {
	ID            string                 `json:"id"`
	Number        string                 `json:"number"`
	ProductCode   string                 `json:"product_code"`
	Description   string                 `json:"description"`
	MerchantName  string                 `json:"merchant_name"`
	PaymentMethod string                 `json:"payment_method"`
	AmountCents   int64                  `json:"amount_cents"`
	TaxCents      int64                  `json:"tax_cents"`
	RefundedCents int64                  `json:"refunded_cents"`
	NetPaidCents  int64                  `json:"net_paid_cents"`
	SettledSats   int64                  `json:"settled_sats"`
	Currency      string                 `json:"currency"`
	PaidAt        time.Time              `json:"paid_at"`
	AccessEndsAt  *time.Time             `json:"access_ends_at"`
	Adjustments   []apiReceiptAdjustment `json:"adjustments"`
	URL           string                 `json:"url"`
}

func (s *Server) apiReceipts(w http.ResponseWriter, r *http.Request, user *User) {
	if !subscriberAPIQuery(w, r) {
		return
	}
	receipts, err := s.store.ReceiptsByPerson(r.Context(), user.PersonID)
	if err != nil {
		s.subscriberAPIError(w, err)
		return
	}
	items := []apiReceipt{}
	for _, receipt := range receipts {
		// Deliberately exclude buyer email and provider/internal source references.
		item := apiReceipt{ID: receipt.ID, Number: receipt.ReceiptNumber, ProductCode: receipt.ProductCode, Description: receipt.Description, MerchantName: receipt.MerchantName, PaymentMethod: receipt.Provider, AmountCents: receipt.AmountCents, TaxCents: receipt.TaxCents, RefundedCents: receipt.RefundedCents(), NetPaidCents: receipt.NetPaidCents(), SettledSats: receipt.SettledSats, Currency: receipt.Currency, PaidAt: receipt.PaidAt, AccessEndsAt: receipt.AccessEndsAt, Adjustments: []apiReceiptAdjustment{}, URL: "/account/receipts/" + receipt.ID}
		for _, a := range receipt.Adjustments {
			item.Adjustments = append(item.Adjustments, apiReceiptAdjustment{a.AdjustmentNumber, a.AmountCents, a.AmountSatoshis, a.Currency, a.Reason, a.AdjustedAt})
		}
		items = append(items, item)
	}
	apiJSON(w, 200, map[string]any{"items": items})
}
