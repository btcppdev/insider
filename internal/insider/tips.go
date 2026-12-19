package insider

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	MinimumTipSats int64 = 21
	MaximumTipSats int64 = 1_000_000
)

type tipInput struct {
	AmountSats int64 `json:"amount_sats"`
}

type tipAuthor struct {
	PersonID string `json:"person_id"`
	Name     string `json:"name"`
}

type upstreamTipRequest struct {
	Funding         bool          `json:"funding,omitempty"`
	ContributorID   string        `json:"contributor_id,omitempty"`
	PublicationID   string        `json:"publication_id"`
	PublicationSlug string        `json:"publication_slug"`
	CanonicalURL    string        `json:"canonical_url"`
	Title           string        `json:"title"`
	AmountSats      int64         `json:"amount_sats"`
	Authors         []tipAuthor   `json:"authors"`
	Allocation      TipAllocation `json:"allocation"`
}

type TipInvoice struct {
	FundingAmountCents *int64    `json:"funding_amount_cents,omitempty"`
	FundingStatus      string    `json:"funding_status,omitempty"`
	ID                 string    `json:"id"`
	AmountSats         int64     `json:"amount_sats"`
	PaymentRequest     string    `json:"payment_request"`
	LightningURI       string    `json:"lightning_uri"`
	QRCodeURL          string    `json:"qr_code_url,omitempty"`
	ExpiresAt          time.Time `json:"expires_at"`
	Status             string    `json:"status"`
	AuthorPoolBPS      int       `json:"author_pool_bps"`
}

type TipStatus struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (server *Server) createTip(w http.ResponseWriter, r *http.Request) {
	if server.rejectClosedPurchase(w, r) {
		return
	}
	if !server.tipsEnabled() {
		writeJSONError(w, "Lightning tips are not configured", http.StatusServiceUnavailable)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		writeJSONError(w, "cross-site tip requests are not allowed", http.StatusForbidden)
		return
	}
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	if !publication.hasLinkedAuthors() {
		writeJSONError(w, "Tips are unavailable until the author profiles are linked", http.StatusConflict)
		return
	}
	mediaType, _, mediaTypeErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaTypeErr != nil || mediaType != "application/json" {
		writeJSONError(w, "tip request must be JSON", http.StatusUnsupportedMediaType)
		return
	}
	var input tipInput
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSONError(w, "invalid tip request", http.StatusBadRequest)
		return
	}
	if err := ensureJSONEnd(decoder); err != nil {
		writeJSONError(w, "invalid tip request", http.StatusBadRequest)
		return
	}
	if input.AmountSats < MinimumTipSats || input.AmountSats > MaximumTipSats {
		writeJSONError(w, fmt.Sprintf("tip must be between %d and %d sats", MinimumTipSats, MaximumTipSats), http.StatusBadRequest)
		return
	}
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); key == "" || len(key) > 200 {
		writeJSONError(w, "a stable Idempotency-Key is required", http.StatusBadRequest)
		return
	}
	authors := make([]tipAuthor, 0, len(publication.Authors))
	for _, author := range publication.Authors {
		authors = append(authors, tipAuthor{PersonID: author.PersonID, Name: author.Name})
	}
	policy, err := server.store.TipSharePolicy(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	allocation, err := policy.Allocate(publication, input.AmountSats)
	if err != nil {
		writeJSONError(w, "An editor needs to review this article's author tip shares before accepting tips.", http.StatusConflict)
		return
	}
	payload := upstreamTipRequest{
		PublicationID: publication.ID, PublicationSlug: publication.Slug,
		CanonicalURL: strings.TrimRight(server.config.BaseURL, "/") + "/p/" + publication.Slug,
		Title:        publication.Title, AmountSats: input.AmountSats, Authors: authors,
		Allocation: allocation,
	}
	campaign, campaignErr := server.store.OpenAccessCampaign(r.Context(), publication.ID)
	if campaignErr != nil && !errors.Is(campaignErr, ErrNotFound) {
		server.internalError(w, campaignErr)
		return
	}
	if campaign != nil {
		payload.Funding = true
		if user, _ := server.sessions.Current(r); user != nil {
			payload.ContributorID = user.PersonID
		}
	}
	var invoice TipInvoice
	if err := server.tipAPI(r, http.MethodPost, server.config.TipEndpoint, payload, &invoice); err != nil {
		server.logger.Printf("create article tip: %v", err)
		writeJSONError(w, "could not create a Lightning invoice", http.StatusBadGateway)
		return
	}
	if invoice.Status == "creating" && validTipID(invoice.ID) && invoice.AmountSats == input.AmountSats {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(TipInvoice{ID: invoice.ID, AmountSats: invoice.AmountSats, Status: "creating", FundingAmountCents: invoice.FundingAmountCents, FundingStatus: invoice.FundingStatus})
		return
	}
	if validTipID(invoice.ID) && invoice.AmountSats == input.AmountSats && (invoice.Status == "paid" || invoice.Status == "expired" || invoice.Status == "failed") {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(TipInvoice{ID: invoice.ID, AmountSats: invoice.AmountSats, Status: invoice.Status, FundingAmountCents: invoice.FundingAmountCents, FundingStatus: invoice.FundingStatus})
		return
	}
	if invoice.ID == "" || invoice.PaymentRequest == "" || invoice.ExpiresAt.IsZero() {
		server.logger.Printf("create article tip: btcpp.dev returned an incomplete invoice")
		writeJSONError(w, "could not create a Lightning invoice", http.StatusBadGateway)
		return
	}
	if !validTipID(invoice.ID) {
		server.logger.Printf("create article tip: btcpp.dev returned an invalid tip ID")
		writeJSONError(w, "could not create a Lightning invoice", http.StatusBadGateway)
		return
	}
	if invoice.AmountSats != 0 && invoice.AmountSats != input.AmountSats {
		server.logger.Printf("create article tip: btcpp.dev returned amount %d for requested amount %d", invoice.AmountSats, input.AmountSats)
		writeJSONError(w, "could not create a Lightning invoice", http.StatusBadGateway)
		return
	}
	if !validPaymentRequest(invoice.PaymentRequest) {
		server.logger.Printf("create article tip: btcpp.dev returned an invalid payment request")
		writeJSONError(w, "could not create a Lightning invoice", http.StatusBadGateway)
		return
	}
	if invoice.Status != "" && invoice.Status != "unpaid" {
		writeJSONError(w, "could not create a Lightning invoice", http.StatusBadGateway)
		return
	}
	invoice.AmountSats = input.AmountSats
	invoice.LightningURI = "lightning:" + invoice.PaymentRequest
	invoice.QRCodeURL = "/api/tips/" + url.PathEscape(invoice.ID) + "/qr"
	if !invoice.ExpiresAt.After(time.Now()) {
		invoice.PaymentRequest, invoice.LightningURI, invoice.QRCodeURL = "", "", ""
	}
	if invoice.Status == "" {
		invoice.Status = "unpaid"
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(invoice)
}

func (server *Server) tipStatus(w http.ResponseWriter, r *http.Request) {
	if !server.tipsEnabled() {
		writeJSONError(w, "Lightning tips are not configured", http.StatusServiceUnavailable)
		return
	}
	id := r.PathValue("id")
	if !validTipID(id) {
		writeJSONError(w, "invalid tip ID", http.StatusBadRequest)
		return
	}
	endpoint := strings.TrimRight(server.config.TipEndpoint, "/") + "/" + url.PathEscape(id)
	var status TipInvoice
	if err := server.tipAPI(r, http.MethodGet, endpoint, nil, &status); err != nil {
		server.logger.Printf("check article tip %s: %v", id, err)
		writeJSONError(w, "could not check the Lightning payment", http.StatusBadGateway)
		return
	}
	if status.ID == "" {
		status.ID = id
	} else if status.ID != id {
		server.logger.Printf("check article tip %s: btcpp.dev returned ID %q", id, status.ID)
		writeJSONError(w, "could not check the Lightning payment", http.StatusBadGateway)
		return
	}
	if status.Status != "creating" && status.Status != "unpaid" && status.Status != "paid" && status.Status != "expired" && status.Status != "failed" {
		server.logger.Printf("check article tip %s: btcpp.dev returned status %q", id, status.Status)
		writeJSONError(w, "could not check the Lightning payment", http.StatusBadGateway)
		return
	}
	status.QRCodeURL, status.LightningURI = "", ""
	if status.Status == "unpaid" && (!validPaymentRequest(status.PaymentRequest) || status.ExpiresAt.IsZero() || status.AmountSats < MinimumTipSats || status.AmountSats > MaximumTipSats) {
		writeJSONError(w, "could not check the Lightning payment", http.StatusBadGateway)
		return
	}
	if status.Status == "unpaid" && validPaymentRequest(status.PaymentRequest) && status.ExpiresAt.After(time.Now()) && status.AmountSats >= MinimumTipSats && status.AmountSats <= MaximumTipSats {
		status.QRCodeURL = "/api/tips/" + url.PathEscape(id) + "/qr"
		status.LightningURI = "lightning:" + status.PaymentRequest
	} else {
		status.PaymentRequest = ""
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(status)
}

// Serve the backend-generated QR through the same origin. Provider credentials
// and arbitrary upstream image URLs never reach the reader's browser.
func (server *Server) tipQR(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !server.tipsEnabled() {
		writeJSONError(w, "Lightning tips are not configured", http.StatusServiceUnavailable)
		return
	}
	id := r.PathValue("id")
	if !validTipID(id) {
		http.NotFound(w, r)
		return
	}
	endpoint := strings.TrimRight(server.config.TipEndpoint, "/") + "/" + url.PathEscape(id) + "/qr"
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint, nil)
	if err != nil {
		server.internalError(w, err)
		return
	}
	request.Header.Set("Authorization", "Bearer "+server.config.TipToken)
	request.Header.Set("Accept", "image/png")
	client := *server.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		http.Error(w, "QR code unavailable", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusConflict || response.StatusCode == http.StatusNotFound {
		http.Error(w, "Invoice is no longer available", response.StatusCode)
		return
	}
	image, err := io.ReadAll(io.LimitReader(response.Body, (512<<10)+1))
	if err != nil || response.StatusCode != http.StatusOK || len(image) > 512<<10 || !bytes.HasPrefix(image, []byte("\x89PNG\r\n\x1a\n")) {
		http.Error(w, "QR code unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(image)
}

func (server *Server) tipAPI(r *http.Request, method, endpoint string, input, output any) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(r.Context(), method, endpoint, body)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Authorization", "Bearer "+server.config.TipToken)
	if key := strings.TrimSpace(r.Header.Get("Idempotency-Key")); len(key) > 0 && len(key) <= 200 {
		request.Header.Set("Idempotency-Key", key)
	}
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

func (server *Server) tipsEnabled() bool {
	return strings.TrimSpace(server.config.TipEndpoint) != "" && strings.TrimSpace(server.config.TipToken) != ""
}

func validTipID(value string) bool {
	if len(value) < 1 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' || char == '_' {
			continue
		}
		return false
	}
	return true
}

func validPaymentRequest(value string) bool {
	if len(value) < 10 || len(value) > 10_000 || !strings.HasPrefix(strings.ToLower(value), "ln") {
		return false
	}
	for _, char := range value {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' {
			continue
		}
		return false
	}
	return true
}

func ensureJSONEnd(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}
