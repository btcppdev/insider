package insider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type directMailerMessage struct {
	ID, To, Subject, Text, HTML, UnsubscribeURL string
}

// DirectMailer submits to the shared queue; success means queue acceptance, not
// provider delivery.
type DirectMailer struct {
	Endpoint, Secret, From, Domain string
	HTTP                           *http.Client
}

// QueueAcceptance distinguishes an asynchronous queue from a delivery provider.
func (s DirectMailer) QueueAcceptance() bool { return true }

type directMailerJob struct {
	JobKey         string `json:"job_key"`
	To             string `json:"to_addr"`
	From           string `json:"from_addr"`
	FromName       string `json:"from_name,omitempty"`
	Subject        string `json:"title"`
	Text           string `json:"text_body"`
	HTML           string `json:"html_body,omitempty"`
	SendAt         int64  `json:"send_at"`
	Domain         string `json:"mail_domain"`
	UnsubscribeURL string `json:"unsubscribe_url,omitempty"`
}

func (s DirectMailer) endpoint() (*url.URL, error) {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("invalid mailer endpoint")
	}
	loopback := u.Hostname() == "localhost"
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, errors.New("mailer endpoint requires HTTPS")
	}
	u.Path = "/job"
	return u, nil
}

func (s DirectMailer) Validate() error {
	if _, err := s.endpoint(); err != nil {
		return err
	}
	if strings.TrimSpace(s.Secret) == "" || strings.TrimSpace(s.Domain) == "" || strings.ContainsAny(s.Domain, "\r\n") {
		return errors.New("mailer secret and domain are required")
	}
	if _, err := mail.ParseAddress(s.From); err != nil || strings.ContainsAny(s.From, "\r\n") {
		return errors.New("invalid mailer sender")
	}
	return nil
}

func (s DirectMailer) Send(ctx context.Context, m directMailerMessage) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	to, err := mail.ParseAddress(m.To)
	if err != nil || strings.ContainsAny(m.To+m.Subject+m.ID, "\r\n") || strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Subject) == "" || m.Text == "" {
		return "", errors.New("invalid mailer message")
	}
	if m.UnsubscribeURL != "" {
		u, e := url.Parse(m.UnsubscribeURL)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(m.UnsubscribeURL) > 4096 || strings.ContainsAny(m.UnsubscribeURL, "\r\n\t <>") {
			return "", errors.New("invalid mailer unsubscribe URL")
		}
	}
	from, _ := mail.ParseAddress(s.From)
	job := directMailerJob{JobKey: "insider:" + m.ID, To: to.Address, From: from.Address, FromName: from.Name, Subject: m.Subject, Text: m.Text, HTML: m.HTML, SendAt: time.Now().Unix(), Domain: s.Domain, UnsubscribeURL: m.UnsubscribeURL}
	return s.sendJob(ctx, job)
}

// sendJob transmits the previously frozen message without rebuilding its content.
func (s DirectMailer) sendJob(ctx context.Context, job directMailerJob) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(job)
	if err != nil {
		return "", err
	}
	if len(body) > 4<<20 {
		return "", errors.New("mailer message too large")
	}
	if _, err := s.request(ctx, http.MethodPut, "/job", body); err != nil {
		return "", err
	}
	// The queue's duplicate identity combines these three immutable values.
	identity := sha256.Sum256([]byte(job.JobKey + job.To + job.Subject))
	return hex.EncodeToString(identity[:]), nil
}

func (s DirectMailer) request(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	endpoint, _ := s.endpoint()
	endpoint.Path = path
	attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(attempt, method, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("invalid mailer request")
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	// Match the shared mailer's existing timestamp authentication contract.
	sum := sha256.Sum256([]byte(s.Secret + stamp + req.URL.Path + req.Method))
	req.Header.Set("Authorization", hex.EncodeToString(sum[:]))
	req.Header.Set("X-Base58-Timestamp", stamp)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{}
	if s.HTTP != nil {
		client = *s.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("mailer queue acceptance not confirmed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mailer queue returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (256<<10)+1))
	if err != nil || len(raw) > 256<<10 {
		return nil, errors.New("invalid mailer queue response")
	}
	var result struct {
		Success bool `json:"success"`
		Code    int  `json:"code"`
	}
	if err = json.Unmarshal(raw, &result); err != nil || !result.Success || result.Code != 200 {
		return nil, errors.New("mailer queue acceptance not confirmed")
	}
	return raw, nil
}
