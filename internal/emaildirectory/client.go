// Package emaildirectory is the service-scoped client for bitcoin++ contacts.
package emaildirectory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	BaseURL, Token, Service string
	HTTP                    *http.Client
}
type Membership struct {
	Service      string     `json:"service"`
	Newsletter   string     `json:"newsletter"`
	Status       string     `json:"status"`
	Version      int64      `json:"version"`
	DeliveryMode string     `json:"delivery_mode"`
	PausedUntil  *time.Time `json:"paused_until,omitempty"`
}
type Contact struct {
	ID          string       `json:"id"`
	Email       string       `json:"email"`
	Memberships []Membership `json:"memberships"`
}
type Change struct {
	Newsletter      string     `json:"newsletter"`
	Subscribed      bool       `json:"subscribed"`
	ExpectedVersion int64      `json:"expected_version"`
	DeliveryMode    string     `json:"delivery_mode"`
	PausedUntil     *time.Time `json:"paused_until,omitempty"`
}

var ErrConflict = errors.New("central preference changed")

func (c *Client) Validate() error {
	u, e := url.Parse(c.BaseURL)
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost"))) || len(c.Token) < 32 || (c.Service != "alerts" && c.Service != "insider") {
		return errors.New("invalid email directory configuration")
	}
	return nil
}
func (c *Client) call(ctx context.Context, method, path, key string, body any) (*Contact, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+"/api/internal/email-directory/"+c.Service+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	client := &http.Client{Timeout: 15 * time.Second}
	if c.HTTP != nil {
		*client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("email directory unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 409 {
		return nil, ErrConflict
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("email directory HTTP %d", resp.StatusCode)
	}
	var contact Contact
	if err = json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&contact); err != nil || contact.ID == "" || contact.Email == "" {
		return nil, errors.New("invalid directory response")
	}
	return &contact, nil
}
func (c *Client) Resolve(ctx context.Context, email string) (*Contact, error) {
	return c.call(ctx, "POST", "/resolve", "", map[string]string{"email": email})
}
func (c *Client) Get(ctx context.Context, id string) (*Contact, error) {
	if strings.ContainsAny(id, "/?#") {
		return nil, errors.New("invalid contact")
	}
	return c.call(ctx, "GET", "/contacts/"+id, "", nil)
}
func (c *Client) Change(ctx context.Context, id, key string, changes []Change, seed bool) (*Contact, error) {
	if strings.ContainsAny(id, "/?#") {
		return nil, errors.New("invalid contact")
	}
	return c.call(ctx, "PUT", "/contacts/"+id, key, struct {
		Changes []Change `json:"changes"`
		Import  bool     `json:"import_only"`
	}{changes, seed})
}
func (c *Contact) Membership(list string) Membership {
	for _, m := range c.Memberships {
		if m.Newsletter == list {
			return m
		}
	}
	return Membership{Newsletter: list, DeliveryMode: "as_published"}
}
func (m Membership) Allowed(now time.Time) bool {
	return m.Status == "subscribed" && (m.PausedUntil == nil || !m.PausedUntil.After(now))
}
func Key(value string) string { return fmt.Sprintf("directory-%x", sha256.Sum256([]byte(value))) }

type Account struct {
	PersonID  string `json:"person_id"`
	ContactID string `json:"contact_id"`
	Email     string `json:"email"`
	Created   bool   `json:"created"`
}

func (c *Client) VerifiedAccount(ctx context.Context, email, proof string) (*Account, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]string{"email": email, "proof_id": proof})
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.BaseURL, "/")+"/api/internal/email-directory/"+c.Service+"/verified-account", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	if c.HTTP != nil {
		*client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("account service unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("account service HTTP %d", resp.StatusCode)
	}
	var account Account
	if err = json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(&account); err != nil || account.PersonID == "" || account.ContactID == "" || !strings.EqualFold(account.Email, email) {
		return nil, errors.New("invalid account response")
	}
	return &account, nil
}
