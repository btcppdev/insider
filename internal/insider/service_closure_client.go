package insider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ClosureClient struct {
	BaseURL    string
	HTTPClient *http.Client
}

var ErrServiceClosure = errors.New("bitcoin++ returned invalid or unavailable service closure status")

type ServiceClosure struct {
	Service  string     `json:"service"`
	AsOf     time.Time  `json:"asOf"`
	ClosesAt *time.Time `json:"closesAt"`
}

// ServiceClosure reads public timing from the configured bitcoin++ origin. It
// needs no account token or client secret. Callers must retain a learned cutoff
// across failed fetches; a failed request never means the service has reopened.
func (c *ClosureClient) ServiceClosure(ctx context.Context, service string, now time.Time) (*ServiceClosure, error) {
	if service != "alerts" && service != "insider" {
		return nil, ErrServiceClosure
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(c.BaseURL), "/"))
	if err != nil || base.Host == "" || base.User != nil {
		return nil, ErrServiceClosure
	}
	ip := net.ParseIP(base.Hostname())
	loopback := base.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if base.Scheme != "https" && !(base.Scheme == "http" && loopback) {
		return nil, ErrServiceClosure
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/api/v1/services/" + service + "/closure"
	base.RawPath, base.RawQuery, base.Fragment = "", "", ""
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return nil, ErrServiceClosure
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{}
	if c.HTTPClient != nil {
		client = *c.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrServiceClosure
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, ErrServiceClosure
	}
	const limit = 8192
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, ErrServiceClosure
	}
	var envelope struct {
		Data *struct {
			Service  string          `json:"service"`
			AsOf     time.Time       `json:"asOf"`
			ClosesAt json.RawMessage `json:"closesAt"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Data == nil {
		return nil, ErrServiceClosure
	}
	data := envelope.Data
	if data.Service != service || data.AsOf.IsZero() || data.AsOf.After(now.Add(30*time.Second)) || now.Sub(data.AsOf) > 5*time.Minute || len(data.ClosesAt) == 0 {
		return nil, ErrServiceClosure
	}
	out := &ServiceClosure{Service: service, AsOf: data.AsOf}
	if json.Unmarshal(data.ClosesAt, &out.ClosesAt) != nil {
		return nil, ErrServiceClosure
	}
	if out.ClosesAt != nil && (out.ClosesAt.IsZero() || out.ClosesAt.Nanosecond() != 0) {
		return nil, ErrServiceClosure
	}
	return out, nil
}
