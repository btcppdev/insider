package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrDeliveryUncertain = errors.New("X acceptance is unknown; review the publication account before attempting another post")
var xPostID = regexp.MustCompile(`^[0-9]{1,30}$`)

type XPost struct {
	Key, Text, Attempt, State, PostID string
	Format, ArticleID                 string
	Payload                           json.RawMessage
}
type XPostStore interface {
	ReserveXPost(context.Context, *Delivery, string) (XPost, error)
	ReserveXArticle(context.Context, *Delivery, json.RawMessage) (XPost, error)
	SaveXArticleDraft(context.Context, XPost, string) error
	BeginXArticlePublish(context.Context, *Delivery, XPost) error
	FinishXPost(context.Context, XPost, string, string) error
}
type XPublisher struct {
	TokenSource     func(context.Context) (string, error)
	Token           string
	Store           XPostStore
	HTTP            *http.Client
	endpoint        string
	articleEndpoint string
	mediaEndpoint   string
	CoverImage      func(context.Context, string) (image.Image, error)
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
	if x == nil || (x.Token == "" && x.TokenSource == nil) || x.Store == nil {
		return DeliveryResult{}, ErrDestinationNotConfigured
	}
	if x.TokenSource != nil {
		token, err := x.TokenSource(ctx)
		if err != nil {
			return DeliveryResult{}, err
		}
		// Keep the refreshed bearer token local to this delivery; concurrent jobs
		// must not race on the shared publisher or fall back to a legacy account.
		copy := *x
		copy.Token, copy.TokenSource = token, nil
		return copy.Deliver(ctx, p, d, canonical)
	}
	var saved XPost
	var err error
	if p.XFormat == "article" {
		payload, buildErr := xArticlePayload(p, canonical)
		if buildErr != nil {
			return DeliveryResult{}, buildErr
		}
		saved, err = x.Store.ReserveXArticle(ctx, d, payload)
	} else {
		saved, err = x.Store.ReserveXPost(ctx, d, xAnnouncement(p, canonical))
	}
	if err != nil {
		return DeliveryResult{}, err
	}
	if saved.State == "accepted" {
		return DeliveryResult{ExternalID: saved.PostID}, nil
	}
	if saved.Format == "article" {
		return x.deliverArticle(ctx, d, saved)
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

func (s *MemoryStore) ReserveXPost(ctx context.Context, d *Delivery, text string) (XPost, error) {
	return s.reserveXPost(ctx, d, XPost{Text: text, Format: "post"})
}
func (s *MemoryStore) ReserveXArticle(ctx context.Context, d *Delivery, payload json.RawMessage) (XPost, error) {
	return s.reserveXPost(ctx, d, XPost{Format: "article", Payload: append(json.RawMessage(nil), payload...)})
}
func (s *MemoryStore) reserveXPost(_ context.Context, d *Delivery, next XPost) (XPost, error) {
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
		if old.State != "retry" && old.State != "drafted" {
			return XPost{}, ErrDeliveryUncertain
		}
		next = old
	} else if staged := s.xArticleStages[d.PublicationID]; next.Format == "article" && staged != nil && staged.State == "ready" && staged.SourceDigest == xArticleDigest(next.Payload) {
		next.ArticleID = staged.ArticleID
	}
	next.Key, next.Attempt, next.State = d.IdempotencyKey, randomUUID(), xAttemptState(next)
	s.xPosts[next.Key] = next
	return next, nil
}
func (s *MemoryStore) FinishXPost(_ context.Context, attempt XPost, state, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.xPosts[attempt.Key]
	if old.Attempt != attempt.Attempt || (old.State != "sending" && old.State != "drafting" && old.State != "publishing") {
		return ErrNotFound
	}
	old.State, old.PostID = state, id
	s.xPosts[old.Key] = old
	return nil
}
func (s *PostgresStore) ReserveXPost(ctx context.Context, d *Delivery, text string) (XPost, error) {
	return s.reserveXPost(ctx, d, XPost{Text: text, Format: "post"})
}
func (s *PostgresStore) ReserveXArticle(ctx context.Context, d *Delivery, payload json.RawMessage) (XPost, error) {
	return s.reserveXPost(ctx, d, XPost{Format: "article", Payload: payload})
}
func (s *PostgresStore) reserveXPost(ctx context.Context, d *Delivery, next XPost) (XPost, error) {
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
	err = tx.QueryRow(ctx, `SELECT job_key,text,attempt::text,state,post_id,format,payload,article_id FROM insider_x_posts WHERE job_key=$1 FOR UPDATE`, d.IdempotencyKey).Scan(&old.Key, &old.Text, &old.Attempt, &old.State, &old.PostID, &old.Format, &old.Payload, &old.ArticleID)
	if err == nil {
		if old.State == "accepted" {
			return old, tx.Commit(ctx)
		}
		if old.State != "retry" && old.State != "drafted" {
			return XPost{}, ErrDeliveryUncertain
		}
		next = old
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return XPost{}, err
	} else if next.Format == "article" {
		stage, stageErr := scanXArticleStage(tx.QueryRow(ctx, xArticleStageSelect+` WHERE publication_id=$1::uuid`, d.PublicationID))
		if stageErr != nil && !errors.Is(stageErr, ErrNotFound) {
			return XPost{}, stageErr
		}
		if stage != nil && stage.State == "ready" && stage.SourceDigest == xArticleDigest(next.Payload) {
			next.ArticleID = stage.ArticleID
		}
	}
	next.Key, next.Attempt, next.State = d.IdempotencyKey, randomUUID(), xAttemptState(next)
	_, err = tx.Exec(ctx, `INSERT INTO insider_x_posts(job_key,text,attempt,state,format,payload,article_id) VALUES($1,$2,$3,$4,$5,$6::jsonb,$7) ON CONFLICT(job_key) DO UPDATE SET attempt=excluded.attempt,state=excluded.state`, next.Key, next.Text, next.Attempt, next.State, next.Format, nonemptyJSONObject(next.Payload), next.ArticleID)
	if err != nil {
		return XPost{}, err
	}
	return next, tx.Commit(ctx)
}
func (s *PostgresStore) FinishXPost(ctx context.Context, attempt XPost, state, id string) error {
	result, err := s.pool.Exec(ctx, `UPDATE insider_x_posts SET state=$3,post_id=$4 WHERE job_key=$1 AND attempt=$2 AND state IN ('sending','drafting','publishing')`, attempt.Key, attempt.Attempt, state, id)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}
