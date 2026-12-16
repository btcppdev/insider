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
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Drafts are private remote previews. Only the exact current payload may be
// adopted by the durable publication outbox; replaced drafts are never sent.
type XArticleStage struct {
	PublicationID, SourceDigest, ArticleID, State, Attempt, LastError string
	LeaseUntil, RetryAt, UpdatedAt                                    time.Time
	ObsoleteIDs                                                       []string
}

type XArticleStageStore interface {
	XArticleStage(context.Context, string) (*XArticleStage, error)
	ReserveXArticleStage(context.Context, *Publication, string, time.Time) (*XArticleStage, bool, error)
	CompleteXArticleStage(context.Context, *XArticleStage, string, string, time.Time) error
}

func xArticleDigest(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func cloneXArticleStage(s *XArticleStage) *XArticleStage {
	if s == nil {
		return nil
	}
	copy := *s
	copy.ObsoleteIDs = append([]string(nil), s.ObsoleteIDs...)
	return &copy
}

func reserveArticleStage(old *XArticleStage, p *Publication, digest string, now time.Time) (*XArticleStage, bool) {
	if old != nil {
		if old.State == "creating" && old.LeaseUntil.After(now) {
			return old, false
		}
		if old.SourceDigest == digest && (old.State == "ready" || old.RetryAt.After(now)) {
			return old, false
		}
	}
	next := cloneXArticleStage(old)
	if next == nil {
		next = &XArticleStage{PublicationID: p.ID}
	}
	if next.ArticleID != "" {
		next.ObsoleteIDs = append(next.ObsoleteIDs, next.ArticleID)
	}
	next.SourceDigest, next.ArticleID, next.State = digest, "", "creating"
	next.Attempt, next.LastError = randomUUID(), ""
	next.LeaseUntil, next.RetryAt, next.UpdatedAt = now.Add(time.Minute), now, now
	return next, true
}

func (s *MemoryStore) XArticleStage(_ context.Context, id string) (*XArticleStage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.xArticleStages[id] == nil {
		return nil, ErrNotFound
	}
	return cloneXArticleStage(s.xArticleStages[id]), nil
}

func (s *MemoryStore) ReserveXArticleStage(_ context.Context, p *Publication, digest string, now time.Time) (*XArticleStage, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.publications[p.ID]
	if current == nil || !current.UpdatedAt.Equal(p.UpdatedAt) || !canStageXArticle(current) {
		return nil, false, ErrEditorialConflict
	}
	next, claimed := reserveArticleStage(s.xArticleStages[p.ID], p, digest, now)
	if claimed {
		if s.xArticleStages == nil {
			s.xArticleStages = map[string]*XArticleStage{}
		}
		s.xArticleStages[p.ID] = next
	}
	return cloneXArticleStage(next), claimed, nil
}

func (s *MemoryStore) CompleteXArticleStage(_ context.Context, attempt *XArticleStage, id, message string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.xArticleStages[attempt.PublicationID]
	if current == nil || current.Attempt != attempt.Attempt || current.State != "creating" {
		return ErrNotFound
	}
	finishArticleStage(current, id, message, now)
	return nil
}

func finishArticleStage(s *XArticleStage, id, message string, now time.Time) {
	s.ArticleID, s.LastError, s.UpdatedAt = id, boundedError(message), now
	s.State = "ready"
	if id == "" {
		s.State, s.RetryAt = "failed", now.Add(time.Minute)
	}
}

const xArticleStageSelect = `SELECT publication_id::text,source_digest,article_id,state,attempt::text,lease_until,retry_at,last_error,obsolete_ids,updated_at FROM insider_x_article_staging`

func scanXArticleStage(row rowScanner) (*XArticleStage, error) {
	s := new(XArticleStage)
	var obsolete []byte
	if err := row.Scan(&s.PublicationID, &s.SourceDigest, &s.ArticleID, &s.State, &s.Attempt, &s.LeaseUntil, &s.RetryAt, &s.LastError, &obsolete, &s.UpdatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := json.Unmarshal(obsolete, &s.ObsoleteIDs); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *PostgresStore) XArticleStage(ctx context.Context, id string) (*XArticleStage, error) {
	return scanXArticleStage(s.pool.QueryRow(ctx, xArticleStageSelect+` WHERE publication_id=$1::uuid`, id))
}

func (s *PostgresStore) ReserveXArticleStage(ctx context.Context, p *Publication, digest string, now time.Time) (*XArticleStage, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)
	current, err := scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, p.ID))
	if err != nil {
		return nil, false, err
	}
	if !current.UpdatedAt.Equal(p.UpdatedAt) || !canStageXArticle(current) {
		return nil, false, ErrEditorialConflict
	}
	old, err := scanXArticleStage(tx.QueryRow(ctx, xArticleStageSelect+` WHERE publication_id=$1::uuid FOR UPDATE`, p.ID))
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, false, err
	}
	next, claimed := reserveArticleStage(old, p, digest, now)
	if claimed {
		obsolete, _ := json.Marshal(append([]string{}, next.ObsoleteIDs...))
		_, err = tx.Exec(ctx, `INSERT INTO insider_x_article_staging(publication_id,source_digest,article_id,state,attempt,lease_until,retry_at,last_error,obsolete_ids,updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10) ON CONFLICT(publication_id) DO UPDATE SET
		source_digest=excluded.source_digest,article_id=excluded.article_id,state=excluded.state,attempt=excluded.attempt,lease_until=excluded.lease_until,retry_at=excluded.retry_at,last_error=excluded.last_error,obsolete_ids=excluded.obsolete_ids,updated_at=excluded.updated_at`,
			next.PublicationID, next.SourceDigest, next.ArticleID, next.State, next.Attempt, next.LeaseUntil, next.RetryAt, next.LastError, obsolete, next.UpdatedAt)
		if err != nil {
			return nil, false, err
		}
	}
	return next, claimed, tx.Commit(ctx)
}

func (s *PostgresStore) CompleteXArticleStage(ctx context.Context, attempt *XArticleStage, id, message string, now time.Time) error {
	next := cloneXArticleStage(attempt)
	finishArticleStage(next, id, message, now)
	result, err := s.pool.Exec(ctx, `UPDATE insider_x_article_staging SET article_id=$3,state=$4,last_error=$5,retry_at=$6,updated_at=$7 WHERE publication_id=$1::uuid AND attempt=$2::uuid AND state='creating'`, next.PublicationID, next.Attempt, next.ArticleID, next.State, next.LastError, next.RetryAt, now)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

func canStageXArticle(p *Publication) bool {
	return p.Status == StatusScheduled && p.XFormat == "article" && p.DeliversTo(DestinationX)
}

func (x *XPublisher) StageArticle(ctx context.Context, p *Publication, canonical string) error {
	store, ok := x.Store.(XArticleStageStore)
	if !ok {
		return ErrDestinationNotConfigured
	}
	payload, err := xArticlePayload(p, canonical)
	if err != nil {
		return err
	}
	// Avoid token refreshes or remote requests for a preview that is current.
	if old, err := store.XArticleStage(ctx, p.ID); err == nil && old.State == "ready" && old.SourceDigest == xArticleDigest(payload) {
		return nil
	}
	token := x.Token
	if x.TokenSource != nil {
		token, err = x.TokenSource(ctx)
		if err != nil {
			return err
		}
	}
	if token == "" {
		return ErrDestinationNotConfigured
	}
	stage, claimed, err := store.ReserveXArticleStage(ctx, p, xArticleDigest(payload), time.Now().UTC())
	if err != nil || !claimed {
		return err
	}
	endpoint := strings.TrimRight(x.articleEndpoint, "/")
	if endpoint == "" {
		endpoint = "https://api.x.com/2/articles"
	}
	id, createErr := x.createStagedDraft(ctx, token, endpoint+"/draft", payload)
	message := ""
	if createErr != nil {
		message = createErr.Error()
	}
	saveContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := store.CompleteXArticleStage(saveContext, stage, id, message, time.Now().UTC()); err != nil {
		return err
	}
	return createErr
}

func (x *XPublisher) createStagedDraft(ctx context.Context, token, endpoint string, payload []byte) (string, error) {
	payload, err := x.prepareArticleCover(ctx, token, payload)
	if err != nil {
		return "", err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second}
	if x.HTTP != nil {
		client = *x.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(r)
	if err != nil {
		return "", errors.New("Could not confirm the X draft. Insider will retry; an extra private draft may appear on X.")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("X could not create the draft (HTTP %d). Insider will retry.", response.StatusCode)
	}
	var result struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if decoder.Decode(&result) != nil || ensureJSONEnd(decoder) != nil || !xArticleID.MatchString(result.Data.ID) {
		return "", errors.New("X returned an unrecognized draft response. Insider will retry; an extra private draft may appear on X.")
	}
	return result.Data.ID, nil
}

func (server *Server) wakeXArticleStaging() {
	select {
	case server.xStagingWake <- struct{}{}:
	default:
	}
}

func (server *Server) runXArticleStaging(ctx context.Context) {
	server.stageScheduledXArticles(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-server.xStagingWake:
		}
		server.stageScheduledXArticles(ctx)
	}
}

func (server *Server) stageScheduledXArticles(ctx context.Context) {
	if server.publisher.X == nil {
		return
	}
	closure, err := server.store.ServiceClosure(ctx)
	if err != nil || closureEffective(closure, time.Now()) {
		return
	}
	publications, err := server.store.List(ctx, true)
	if err != nil {
		server.logger.Printf("load scheduled X drafts: %v", err)
		return
	}
	for _, p := range publications {
		if ctx.Err() != nil {
			return
		}
		if !canStageXArticle(p) {
			continue
		}
		if err := server.publisher.X.StageArticle(ctx, p, server.publisher.canonicalURL(p)); err != nil && !errors.Is(err, ErrEditorialConflict) {
			server.logger.Printf("stage X article %s: %v", p.ID, err)
		}
	}
}

type xArticlePreview struct {
	State       string `json:"state"`
	Message     string `json:"message"`
	Current     bool   `json:"current"`
	HasObsolete bool   `json:"has_obsolete"`
}

func (server *Server) xArticlePreview(ctx context.Context, p *Publication) *xArticlePreview {
	view := &xArticlePreview{State: "syncing", Message: "Updating the X draft with your saved article…"}
	if !canStageXArticle(p) {
		view.State, view.Message = "inactive", "This article is no longer scheduled for X."
		return view
	}
	if server.publisher.X == nil {
		view.State, view.Message = "unavailable", "Connect X publishing to create the preview."
		return view
	}
	if server.xAuthorization != nil {
		connection, err := server.xAuthorization.Store.XConnection(ctx)
		if err != nil || !connection.PublishingEnabled || connection.ReconnectRequired {
			view.State, view.Message = "unavailable", "Enable the connected X account to create the preview."
			return view
		}
	}
	payload, err := xArticlePayload(p, server.publisher.canonicalURL(p))
	if err != nil {
		view.State, view.Message = "failed", err.Error()
		return view
	}
	store, ok := server.store.(XArticleStageStore)
	if !ok {
		view.State, view.Message = "unavailable", "X previews are unavailable."
		return view
	}
	stage, err := store.XArticleStage(ctx, p.ID)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			view.State, view.Message = "failed", "Could not load the X preview status. Reload to try again."
		}
		return view
	}
	view.HasObsolete = len(stage.ObsoleteIDs) > 0
	if stage.SourceDigest != xArticleDigest(payload) {
		return view
	}
	if stage.State == "ready" {
		view.State, view.Current = "ready", true
		view.Message = "The X draft matches your saved article. Saving further edits will replace it automatically."
	} else if stage.State == "failed" {
		view.State, view.Message = "failed", stage.LastError
	}
	return view
}

func (server *Server) xArticleDraftStatus(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	p, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil || !user.CanViewPublication(p) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	apiJSON(w, http.StatusOK, server.xArticlePreview(r.Context(), p))
}
