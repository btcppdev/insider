package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type billingRequest struct {
	PersonID    string `json:"person_id"`
	CheckoutID  string `json:"checkout_id,omitempty"`
	ProductCode string `json:"product_code,omitempty"`
	RequestID   string `json:"request_id,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
	PeriodEnd   int64  `json:"period_end,omitempty"`
}
type billingStatus struct {
	CheckoutID   string `json:"checkout_id"`
	ProductCode  string `json:"product_code"`
	Revision     int64  `json:"revision"`
	Subscription struct {
		State             string `json:"state"`
		CancelAtPeriodEnd bool   `json:"cancelAtPeriodEnd"`
		CollectionPaused  bool   `json:"collectionPaused"`
		CancelAt          int64  `json:"cancelAt"`
		PeriodEnd         int64
	} `json:"subscription"`
	RequestID      string `json:"-"`
	PeriodEndLabel string `json:"-"`
	CanCancel      bool   `json:"-"`
}
type billingResult struct {
	Request        billingRequest
	State, Message string
	Retry          bool
}

func (server *Server) billingAPI(ctx context.Context, action string, in billingRequest, out any) (int, error) {
	base, err := url.Parse(strings.TrimRight(server.config.CommerceManagementEndpoint, "/"))
	if err != nil || base.User != nil || base.RawQuery != "" || base.Fragment != "" || base.Host == "" || (base.Scheme != "https" && !(base.Scheme == "http" && (base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1"))) {
		return 0, errors.New("billing management endpoint invalid")
	}
	if action != "status" && action != "cancel" {
		return 0, errors.New("billing action invalid")
	}
	base.Path += "/" + action
	body, err := json.Marshal(in)
	if err != nil {
		return 0, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String(), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", "Bearer "+server.config.CommerceToken)
	request.Header.Set("Content-Type", "application/json")
	if in.RequestID != "" {
		request.Header.Set("Idempotency-Key", in.RequestID)
	}
	client := *server.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		return response.StatusCode, errors.New("billing request failed")
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if err = decoder.Decode(out); err != nil {
		return response.StatusCode, err
	}
	return response.StatusCode, ensureJSONEnd(decoder)
}

func (server *Server) loadAccountBilling(ctx context.Context, person string) (*billingStatus, string) {
	if server.config.CommerceManagementEndpoint == "" || server.config.CommerceToken == "" {
		return nil, ""
	}
	var status billingStatus
	code, err := server.billingAPI(ctx, "status", billingRequest{PersonID: person}, &status)
	if code == http.StatusNotFound {
		return nil, ""
	}
	if code != http.StatusOK || err != nil || status.CheckoutID == "" || status.Revision < 1 || status.Subscription.PeriodEnd <= 0 || (status.ProductCode != monthlyMembershipProduct && status.ProductCode != openAccessAnnualProduct) {
		return nil, "Billing details are temporarily unavailable. Your reading access is unchanged."
	}
	status.RequestID = randomUUID()
	status.PeriodEndLabel = time.Unix(status.Subscription.PeriodEnd, 0).UTC().Format("January 2, 2006")
	switch status.Subscription.State {
	case "active", "renewal_unpaid", "paused":
		status.CanCancel = !status.Subscription.CancelAtPeriodEnd && status.Subscription.PeriodEnd > time.Now().Unix()
	}
	return &status, ""
}

func (server *Server) cancelMembership(w http.ResponseWriter, r *http.Request) {
	user, _ := server.sessions.Current(r)
	if user == nil || user.PersonID == "" {
		http.Redirect(w, r, "/auth/login?return_to=%2Faccount", http.StatusSeeOther)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	revision, e1 := strconv.ParseInt(r.FormValue("revision"), 10, 64)
	period, e2 := strconv.ParseInt(r.FormValue("period_end"), 10, 64)
	in := billingRequest{PersonID: user.PersonID, CheckoutID: r.FormValue("checkout_id"), ProductCode: r.FormValue("product_code"), RequestID: r.FormValue("request_id"), Revision: revision, PeriodEnd: period}
	if e1 != nil || e2 != nil || revision < 1 || period <= 0 || !validTipID(in.RequestID) || !validTipID(in.CheckoutID) || (in.ProductCode != monthlyMembershipProduct && in.ProductCode != openAccessAnnualProduct) {
		http.Error(w, "Invalid cancellation request. Reload your account.", 400)
		return
	}
	if server.config.CommerceManagementEndpoint == "" || server.config.CommerceToken == "" {
		http.Error(w, "Billing management is unavailable.", 503)
		return
	}
	var result struct {
		RequestID string `json:"request_id"`
		State     string `json:"state"`
	}
	code, err := server.billingAPI(r.Context(), "cancel", in, &result)
	page := &billingResult{Request: in, State: "pending", Retry: true, Message: "We could not confirm cancellation yet. Retry this request to check its status."}
	if err == nil && result.RequestID == in.RequestID {
		switch result.State {
		case "confirmed":
			if code != http.StatusOK {
				break
			}
			page.State = "confirmed"
			page.Retry = false
			page.Message = "Renewal is cancelled. Your already-paid reading access is unchanged."
		case "review":
			page.State = "review"
			page.Retry = false
			page.Message = "This cancellation needs review. Please contact bitcoin++ support; cancellation is not yet confirmed."
		case "pending":
			page.Message = "Your cancellation request is saved and is being confirmed. You can safely check again."
		}
	} else if code == http.StatusConflict || code == http.StatusBadRequest || code == http.StatusNotFound || code == http.StatusUnprocessableEntity {
		page.State = "changed"
		page.Retry = false
		page.Message = "Your billing details changed. Return to your account and review them before cancelling."
	}
	w.Header().Set("Cache-Control", "private, no-store")
	server.render(w, r, "billing_result.tmpl", pageData{Title: "Membership renewal · bitcoin++ Insider", User: user, BillingResult: page})
}
