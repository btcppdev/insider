package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var xArticleID = regexp.MustCompile(`^[0-9]{1,19}$`)

func xAttemptState(post XPost) string {
	if post.Format == "article" {
		if post.ArticleID != "" {
			return "drafted"
		}
		return "drafting"
	}
	return "sending"
}

func (x *XPublisher) deliverArticle(ctx context.Context, delivery *Delivery, saved XPost) (DeliveryResult, error) {
	endpoint := strings.TrimRight(x.articleEndpoint, "/")
	if endpoint == "" {
		endpoint = "https://api.x.com/2/articles"
	}
	if saved.ArticleID == "" {
		payload, err := x.prepareArticleCover(ctx, x.Token, saved.Payload)
		if err != nil {
			// No Article request has been sent yet: media failures are safe to retry.
			if saveErr := x.Store.FinishXPost(ctx, saved, "retry", ""); saveErr != nil {
				return DeliveryResult{}, saveErr
			}
			return DeliveryResult{}, err
		}
		var response struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := x.articleRequest(ctx, saved, endpoint+"/draft", payload, http.StatusCreated, &response); err != nil {
			return DeliveryResult{}, err
		}
		if !xArticleID.MatchString(response.Data.ID) {
			return DeliveryResult{}, ErrDeliveryUncertain
		}
		if err := x.Store.SaveXArticleDraft(ctx, saved, response.Data.ID); err != nil {
			return DeliveryResult{}, ErrDeliveryUncertain
		}
		saved.ArticleID = response.Data.ID
	}
	// The draft ID is durable before publishing. Check the lease and cancellation
	// again, then persist the attempt before making this public side effect.
	if err := x.Store.BeginXArticlePublish(ctx, delivery, saved); err != nil {
		return DeliveryResult{}, err
	}
	var response struct {
		Data struct {
			PostID string `json:"post_id"`
		} `json:"data"`
	}
	if err := x.articleRequest(ctx, saved, endpoint+"/"+saved.ArticleID+"/publish", nil, http.StatusOK, &response); err != nil {
		return DeliveryResult{}, err
	}
	if !xPostID.MatchString(response.Data.PostID) {
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	if err := x.Store.FinishXPost(ctx, saved, "accepted", response.Data.PostID); err != nil {
		return DeliveryResult{}, ErrDeliveryUncertain
	}
	return DeliveryResult{ExternalID: response.Data.PostID}, nil
}

func (x *XPublisher) articleRequest(ctx context.Context, saved XPost, endpoint string, body []byte, success int, output any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ErrDeliveryUncertain
	}
	request.Header.Set("Authorization", "Bearer "+x.Token)
	request.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second}
	if x.HTTP != nil {
		client = *x.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return ErrDeliveryUncertain
	}
	defer response.Body.Close()
	if response.StatusCode != success {
		switch response.StatusCode {
		case 400, 401, 402, 403, 404, 422, 429:
			if err := x.Store.FinishXPost(ctx, saved, "retry", ""); err != nil {
				return ErrDeliveryUncertain
			}
			return fmt.Errorf("X rejected the Article request (HTTP %d)", response.StatusCode)
		default:
			return ErrDeliveryUncertain
		}
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if decoder.Decode(output) != nil || ensureJSONEnd(decoder) != nil {
		return ErrDeliveryUncertain
	}
	return nil
}

func (s *MemoryStore) SaveXArticleDraft(_ context.Context, attempt XPost, articleID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.xPosts[attempt.Key]
	if old.Attempt != attempt.Attempt || old.State != "drafting" || !xArticleID.MatchString(articleID) {
		return ErrNotFound
	}
	old.ArticleID, old.State = articleID, "drafted"
	s.xPosts[old.Key] = old
	return nil
}

func (s *MemoryStore) BeginXArticlePublish(_ context.Context, d *Delivery, attempt XPost) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.xPosts[attempt.Key]
	if attempt.Key != d.IdempotencyKey || old.Attempt != attempt.Attempt || old.State != "drafted" || old.ArticleID != attempt.ArticleID {
		return ErrNotFound
	}
	for _, current := range s.deliveries[d.PublicationID] {
		if current.ID == d.ID && current.Status == DeliveryProcessing && current.Attempts == d.Attempts && current.LeasedBy == d.LeasedBy && current.LeaseUntil != nil && current.LeaseUntil.After(time.Now()) {
			old.State = "publishing"
			s.xPosts[old.Key] = old
			return nil
		}
	}
	return ErrNotFound
}

func (s *PostgresStore) SaveXArticleDraft(ctx context.Context, attempt XPost, articleID string) error {
	if !xArticleID.MatchString(articleID) {
		return ErrNotFound
	}
	result, err := s.pool.Exec(ctx, `UPDATE insider_x_posts SET article_id=$3,state='drafted' WHERE job_key=$1 AND attempt=$2 AND state='drafting'`, attempt.Key, attempt.Attempt, articleID)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) BeginXArticlePublish(ctx context.Context, d *Delivery, attempt XPost) error {
	if attempt.Key != d.IdempotencyKey {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM insider_deliveries WHERE id=$1 AND status='processing' AND attempts=$2 AND leased_by=$3 AND lease_until>now() FOR UPDATE`, d.ID, d.Attempts, d.LeasedBy).Scan(&id); err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE insider_x_posts SET state='publishing' WHERE job_key=$1 AND attempt=$2 AND state='drafted' AND article_id=$3`, attempt.Key, attempt.Attempt, attempt.ArticleID)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
