package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

type ticketBenefitEvent struct {
	Name string `json:"name"`
	Date string `json:"date"`
	Path string `json:"path"`
	URL  string `json:"-"`
}
type ticketBenefit struct {
	Status   string               `json:"status"`
	Code     string               `json:"code"`
	EndsAt   time.Time            `json:"ends_at"`
	Events   []ticketBenefitEvent `json:"events"`
	EndLabel string               `json:"-"`
}

func (s *Server) loadTicketBenefit(ctx context.Context, person string) (*ticketBenefit, string) {
	if s.config.CommerceCheckoutEndpoint == "" || s.config.CommerceToken == "" {
		return nil, ""
	}
	endpoint, err := url.Parse(s.config.CommerceCheckoutEndpoint)
	if err != nil || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Host == "" || (endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && (endpoint.Hostname() == "localhost" || endpoint.Hostname() == "127.0.0.1"))) {
		return nil, "Your event benefit is temporarily unavailable."
	}
	endpoint.Path = path.Join(path.Dir(strings.TrimRight(endpoint.Path, "/")), "ticket-benefit")
	body, _ := json.Marshal(map[string]string{"person_id": person})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, "Your event benefit is temporarily unavailable."
	}
	req.Header.Set("Authorization", "Bearer "+s.config.CommerceToken)
	req.Header.Set("Content-Type", "application/json")
	client := *s.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, "Your event benefit is temporarily unavailable."
	}
	defer resp.Body.Close()
	// An older commerce deployment does not yet expose this benefit.
	if resp.StatusCode == 404 {
		return nil, ""
	}
	if resp.StatusCode != 200 {
		return nil, "Your event benefit is temporarily unavailable."
	}
	var benefit ticketBenefit
	dec := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	if dec.Decode(&benefit) != nil || ensureJSONEnd(dec) != nil {
		return nil, "Your event benefit is temporarily unavailable."
	}
	if err = benefit.prepare(s.config.BitcoinPlusPlus); err != nil {
		s.logger.Printf("ticket benefit response: %v", err)
		return nil, "Your event benefit is temporarily unavailable."
	}
	if benefit.Status == "none" || benefit.Status == "excluded" || benefit.Status == "revoked" {
		return nil, ""
	}
	return &benefit, ""
}

func (b *ticketBenefit) prepare(base string) error {
	switch b.Status {
	case "none", "excluded", "revoked":
		return nil
	case "available", "used", "expired":
	default:
		return errors.New("invalid benefit status")
	}
	if b.EndsAt.IsZero() {
		return errors.New("missing benefit expiry")
	}
	b.EndLabel = b.EndsAt.UTC().Format("January 2, 2006")
	if b.Status == "available" {
		if !b.EndsAt.After(time.Now()) || !strings.HasPrefix(b.Code, "INSIDER-") || len(b.Code) != 24 {
			return errors.New("invalid benefit code")
		}
		for _, c := range strings.TrimPrefix(b.Code, "INSIDER-") {
			if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F') {
				return errors.New("invalid benefit code")
			}
		}
	}
	for i := range b.Events {
		e := &b.Events[i]
		if !strings.HasPrefix(e.Path, "/insider/ticket-benefit/") || !lifecycleUUID.MatchString(strings.TrimPrefix(e.Path, "/insider/ticket-benefit/")) {
			return errors.New("invalid benefit destination")
		}
		e.URL = strings.TrimRight(base, "/") + e.Path
	}
	return nil
}
