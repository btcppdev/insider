package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrDeliveryUncertain = errors.New("X acceptance is unknown; review the publication account before attempting another post")
var xPostID = regexp.MustCompile(`^[0-9]{1,30}$`)

type XPost struct{ Key, Text, Attempt, State, PostID string }
type XPostStore interface {
	ReserveXPost(context.Context, *Delivery, string) (XPost, error)
	FinishXPost(context.Context, XPost, string, string) error
}
type XPublisher struct {
	Token    string
	Store    XPostStore
	HTTP     *http.Client
	endpoint string
}

func xAnnouncement(publication *Publication, canonical string) string {
	// A conservative headline bound also accommodates double-weight characters.
	title := []rune(strings.Join(strings.Fields(publication.Title), " "))
	if len(title) > 100 {
		title = append(title[:99], '…')
	}
	return string(title) + "\n\n" + canonical
}

func (x *XPublisher) Deliver(ctx context.Context, p *Publication, d *Delivery, canonical string) (DeliveryResult, error) {
	if x == nil || x.Token == "" || x.Store == nil {
		return DeliveryResult{}, ErrDestinationNotConfigured
	}
	saved, err := x.Store.ReserveXPost(ctx, d, xAnnouncement(p, canonical))
	if err != nil {
		return DeliveryResult{}, err
	}
	if saved.State == "accepted" {
		return DeliveryResult{ExternalID: saved.PostID}, nil
	}
	body, _ := json.Marshal(map[string]string{"text": saved.Text})
	endpoint := x.endpoint
	if endpoint == "" {
		endpoint = "https://api.x.com/2/tweets"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	request.Header.Set("Authorization", "Bearer "+x.Token)
	request.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 15 * time.Second}
	if x.HTTP != nil {
		client = *x.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		// Explicit client rejections can retry. Transport failures and server
		// errors may hide an accepted post and require reconciliation instead.
		if response.StatusCode == 400 || response.StatusCode == 401 || response.StatusCode == 403 || response.StatusCode == 404 || response.StatusCode == 422 || response.StatusCode == 429 {
			if err := x.Store.FinishXPost(ctx, saved, "retry", ""); err != nil {
				return DeliveryResult{}, ErrDeliveryUncertain
			}
			return DeliveryResult{}, fmt.Errorf("X rejected the announcement (HTTP %d)", response.StatusCode)
		}
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	var result struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if decoder.Decode(&result) != nil || ensureJSONEnd(decoder) != nil || !xPostID.MatchString(result.Data.ID) {
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	if err := x.Store.FinishXPost(ctx, saved, "accepted", result.Data.ID); err != nil {
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	return DeliveryResult{ExternalID: result.Data.ID}, nil
}

func (s *MemoryStore) ReserveXPost(_ context.Context, d *Delivery, text string) (XPost, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var current *Delivery
	for _, v := range s.deliveries[d.PublicationID] {
		if v.ID == d.ID {
			current = v
		}
	}
	if current == nil || current.Status != DeliveryProcessing || current.Attempts != d.Attempts || current.LeasedBy != d.LeasedBy || current.LeaseUntil == nil || !current.LeaseUntil.After(time.Now()) {
		return XPost{}, ErrNotFound
	}
	if s.xPosts == nil {
		s.xPosts = map[string]XPost{}
	}
	old, ok := s.xPosts[d.IdempotencyKey]
	if ok {
		if old.State == "accepted" {
			return old, nil
		}
		if old.State != "retry" {
			return XPost{}, ErrDeliveryUncertain
		}
		text = old.Text
	}
	next := XPost{Key: d.IdempotencyKey, Text: text, Attempt: randomUUID(), State: "sending"}
	s.xPosts[next.Key] = next
	return next, nil
}
func (s *MemoryStore) FinishXPost(_ context.Context, attempt XPost, state, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.xPosts[attempt.Key]
	if old.Attempt != attempt.Attempt || old.State != "sending" {
		return ErrNotFound
	}
	old.State, old.PostID = state, id
	s.xPosts[old.Key] = old
	return nil
}
func (s *PostgresStore) ReserveXPost(ctx context.Context, d *Delivery, text string) (XPost, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return XPost{}, err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM insider_deliveries WHERE id=$1 AND status='processing' AND attempts=$2 AND leased_by=$3 AND lease_until>now() FOR UPDATE`, d.ID, d.Attempts, d.LeasedBy).Scan(&id)
	if err != nil {
		return XPost{}, err
	}
	var old XPost
	err = tx.QueryRow(ctx, `SELECT job_key,text,attempt::text,state,post_id FROM insider_x_posts WHERE job_key=$1`, d.IdempotencyKey).Scan(&old.Key, &old.Text, &old.Attempt, &old.State, &old.PostID)
	if err == nil {
		if old.State == "accepted" {
			return old, tx.Commit(ctx)
		}
		if old.State != "retry" {
			return XPost{}, ErrDeliveryUncertain
		}
		text = old.Text
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return XPost{}, err
	}
	next := XPost{Key: d.IdempotencyKey, Text: text, Attempt: randomUUID(), State: "sending"}
	_, err = tx.Exec(ctx, `INSERT INTO insider_x_posts(job_key,text,attempt,state) VALUES($1,$2,$3,'sending') ON CONFLICT(job_key) DO UPDATE SET attempt=excluded.attempt,state='sending'`, next.Key, next.Text, next.Attempt)
	if err != nil {
		return XPost{}, err
	}
	return next, tx.Commit(ctx)
}
func (s *PostgresStore) FinishXPost(ctx context.Context, attempt XPost, state, id string) error {
	result, err := s.pool.Exec(ctx, `UPDATE insider_x_posts SET state=$3,post_id=$4 WHERE job_key=$1 AND attempt=$2 AND state='sending'`, attempt.Key, attempt.Attempt, state, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}
