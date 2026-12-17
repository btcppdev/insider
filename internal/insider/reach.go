package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const reachRefreshInterval = time.Hour

type ArticleView struct {
	PublicationID, Nonce, Kind string
	At                         time.Time
}

type XReachMetrics struct {
	Impressions int64 `json:"impressions"`
	Likes       int64 `json:"likes"`
	Reposts     int64 `json:"reposts"`
	Replies     int64 `json:"replies"`
	Quotes      int64 `json:"quotes"`
}

type ReachMetrics struct {
	Stats                     PublicationStats
	PreviewViews              int64
	CountedSince              *time.Time
	XPostID                   string
	X                         *XReachMetrics
	XObservedAt, XAttemptedAt *time.Time
	XError                    string
}

type ReachStore interface {
	RecordArticleView(context.Context, ArticleView) error
	PublicationReach(context.Context, []string) (map[string]ReachMetrics, error)
	DailyReach(context.Context, []string, time.Time, time.Time) ([]ReachDay, error)
	ClaimXReachRefresh(context.Context, string, string, time.Time) (bool, error)
	SaveXReach(context.Context, string, string, *XReachMetrics, string, time.Time) error
	PruneArticleViewReceipts(context.Context, time.Time) error
}

func (v ArticleView) valid() bool {
	return v.PublicationID != "" && validUUID(v.Nonce) && (v.Kind == "full" || v.Kind == "preview") && !v.At.IsZero()
}

func (u *User) CanViewReach(p *Publication) bool {
	if u == nil || p == nil || !u.CanWrite() {
		return false
	}
	if u.CanEdit() || u.OwnsPublication(p) {
		return true
	}
	for _, author := range p.Contributors {
		if author.PersonID != "" && author.PersonID == u.PersonID {
			return true
		}
	}
	return false
}

func emailOpenRate(stats PublicationStats) string {
	denominator := stats.Sent - stats.Bounced
	if denominator <= 0 {
		return "—"
	}
	// Opens are estimates: mail privacy proxies and forwarded messages affect
	// counts. Do not hide an inconsistent denominator by clamping to 100%.
	return fmt.Sprintf("%.1f%%", 100*float64(stats.UniqueOpens)/float64(denominator))
}

func cloneReach(value ReachMetrics) ReachMetrics {
	if value.X != nil {
		copy := *value.X
		value.X = &copy
	}
	return value
}

func (s *MemoryStore) RecordArticleView(_ context.Context, v ArticleView) error {
	if !v.valid() {
		return errors.New("invalid article view")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.publications[v.PublicationID]
	if p == nil || p.Status != StatusPublished || p.Kind == KindDigest {
		return ErrNotFound
	}
	if s.viewReceipts == nil {
		s.viewReceipts = make(map[string]time.Time)
	}
	for nonce, expiry := range s.viewReceipts {
		if expiry.Before(v.At) {
			delete(s.viewReceipts, nonce)
		}
	}
	if _, exists := s.viewReceipts[v.Nonce]; exists {
		return nil
	}
	s.viewReceipts[v.Nonce] = v.At.Add(20 * time.Minute)
	if s.reach == nil {
		s.reach = make(map[string]ReachMetrics)
	}
	r := s.reach[p.ID]
	if r.CountedSince == nil {
		at := v.At
		r.CountedSince = &at
	}
	if v.Kind == "preview" {
		r.PreviewViews++
	} else {
		stats := s.stats[p.ID]
		stats.WebViews++
		s.stats[p.ID] = stats
	}
	s.reach[p.ID] = r
	if s.reachDaily == nil {
		s.reachDaily = make(map[string]map[string]ReachDay)
	}
	if s.reachDaily[p.ID] == nil {
		s.reachDaily[p.ID] = make(map[string]ReachDay)
	}
	day := reachDayStart(v.At)
	key := day.Format(time.DateOnly)
	daily := s.reachDaily[p.ID][key]
	daily.Day = day
	if v.Kind == "full" {
		daily.FullViews++
	} else {
		daily.PreviewViews++
	}
	s.reachDaily[p.ID][key] = daily
	return nil
}

func (s *MemoryStore) PublicationReach(_ context.Context, ids []string) (map[string]ReachMetrics, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make(map[string]ReachMetrics, len(ids))
	for _, id := range ids {
		if s.publications[id] != nil {
			r := cloneReach(s.reach[id])
			r.Stats = s.stats[id]
			result[id] = r
		}
	}
	return result, nil
}

func (s *MemoryStore) ClaimXReachRefresh(_ context.Context, id, postID string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.publications[id] == nil {
		return false, ErrNotFound
	}
	if s.reach == nil {
		s.reach = make(map[string]ReachMetrics)
	}
	r := s.reach[id]
	if r.XPostID == postID && r.XAttemptedAt != nil && now.Before(r.XAttemptedAt.Add(reachRefreshInterval)) {
		return false, nil
	}
	if r.XPostID != postID {
		r.X, r.XObservedAt = nil, nil
	}
	r.XPostID, r.XAttemptedAt, r.XError = postID, &now, ""
	s.reach[id] = r
	return true, nil
}

func (s *MemoryStore) SaveXReach(_ context.Context, id, postID string, metrics *XReachMetrics, problem string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.reach[id]
	if r.XPostID != postID {
		return nil
	}
	if metrics != nil {
		copy := *metrics
		r.X, r.XObservedAt = &copy, &at
	}
	r.XError = problem
	s.reach[id] = r
	return nil
}

func (s *MemoryStore) PruneArticleViewReceipts(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for nonce, expiry := range s.viewReceipts {
		if expiry.Before(now) {
			delete(s.viewReceipts, nonce)
		}
	}
	return nil
}

func (s *PostgresStore) RecordArticleView(ctx context.Context, v ArticleView) error {
	if !v.valid() {
		return errors.New("invalid article view")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM insider_publications WHERE id=$1::uuid AND status='published' AND kind<>'digest' FOR SHARE`, v.PublicationID).Scan(&id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	inserted, err := tx.Exec(ctx, `INSERT INTO insider_article_view_receipts(nonce,expires_at) VALUES($1::uuid,$2) ON CONFLICT DO NOTHING`, v.Nonce, v.At.Add(20*time.Minute))
	if err != nil {
		return err
	}
	if inserted.RowsAffected() == 0 {
		return nil
	}
	preview := 0
	if v.Kind == "preview" {
		preview = 1
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_article_reach(publication_id,preview_views,counted_since) VALUES($1::uuid,$2,$3)
 ON CONFLICT(publication_id) DO UPDATE SET preview_views=insider_article_reach.preview_views+excluded.preview_views,counted_since=coalesce(insider_article_reach.counted_since,excluded.counted_since)`, id, preview, v.At)
	if err != nil {
		return err
	}
	if v.Kind == "full" {
		_, err = tx.Exec(ctx, `INSERT INTO insider_publication_metrics(publication_id,web_views) VALUES($1::uuid,1)
 ON CONFLICT(publication_id) DO UPDATE SET web_views=insider_publication_metrics.web_views+1`, id)
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_article_reach_daily(publication_id,day,full_views,preview_views) VALUES($1::uuid,$2::date,$3,$4)
 ON CONFLICT(publication_id,day) DO UPDATE SET full_views=insider_article_reach_daily.full_views+excluded.full_views,preview_views=insider_article_reach_daily.preview_views+excluded.preview_views`, id, reachDayStart(v.At), 1-preview, preview)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) PublicationReach(ctx context.Context, ids []string) (map[string]ReachMetrics, error) {
	result := make(map[string]ReachMetrics, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT p.id::text,coalesce(m.recipient_count,0),coalesce(m.sent_count,0),coalesce(m.delivered_count,0),coalesce(m.bounced_count,0),
 coalesce(m.estimated_unique_opens,0)+coalesce(o.unique_opens,0),coalesce(m.estimated_total_opens,0)+coalesce(o.total_opens,0),coalesce(m.web_views,0),
 coalesce(r.preview_views,0),r.counted_since,coalesce(r.x_post_id,''),r.x_metrics,r.x_observed_at,r.x_attempted_at,coalesce(r.x_error,'')
 FROM insider_publications p LEFT JOIN insider_publication_metrics m ON m.publication_id=p.id LEFT JOIN insider_article_reach r ON r.publication_id=p.id
 LEFT JOIN (SELECT publication_id,count(DISTINCT token_hash)::int AS unique_opens,count(*)::int AS total_opens FROM insider_email_open_events WHERE publication_id=ANY($1::uuid[]) GROUP BY publication_id) o ON o.publication_id=p.id
 WHERE p.id=ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var r ReachMetrics
		var raw []byte
		if err := rows.Scan(&id, &r.Stats.Recipients, &r.Stats.Sent, &r.Stats.Delivered, &r.Stats.Bounced, &r.Stats.UniqueOpens, &r.Stats.TotalOpens, &r.Stats.WebViews,
			&r.PreviewViews, &r.CountedSince, &r.XPostID, &raw, &r.XObservedAt, &r.XAttemptedAt, &r.XError); err != nil {
			return nil, err
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &r.X); err != nil {
				return nil, err
			}
		}
		result[id] = r
	}
	return result, rows.Err()
}

func (s *PostgresStore) ClaimXReachRefresh(ctx context.Context, id, postID string, now time.Time) (bool, error) {
	result, err := s.pool.Exec(ctx, `INSERT INTO insider_article_reach(publication_id,x_post_id,x_attempted_at) VALUES($1::uuid,$2,$3)
 ON CONFLICT(publication_id) DO UPDATE SET x_post_id=excluded.x_post_id,x_attempted_at=excluded.x_attempted_at,x_error='',
 x_metrics=CASE WHEN insider_article_reach.x_post_id=excluded.x_post_id THEN insider_article_reach.x_metrics END,
 x_observed_at=CASE WHEN insider_article_reach.x_post_id=excluded.x_post_id THEN insider_article_reach.x_observed_at END
 WHERE insider_article_reach.x_post_id<>excluded.x_post_id OR insider_article_reach.x_attempted_at IS NULL OR insider_article_reach.x_attempted_at<=$4`, id, postID, now, now.Add(-reachRefreshInterval))
	return result.RowsAffected() > 0, err
}

func (s *PostgresStore) SaveXReach(ctx context.Context, id, postID string, metrics *XReachMetrics, problem string, at time.Time) error {
	var raw []byte
	var err error
	if metrics != nil {
		raw, err = json.Marshal(metrics)
		if err != nil {
			return err
		}
	}
	_, err = s.pool.Exec(ctx, `UPDATE insider_article_reach SET x_error=$3,x_metrics=coalesce($4::jsonb,x_metrics),x_observed_at=CASE WHEN $4::jsonb IS NULL THEN x_observed_at ELSE $5 END WHERE publication_id=$1::uuid AND x_post_id=$2`, id, postID, problem, raw, at)
	return err
}

func (s *PostgresStore) PruneArticleViewReceipts(ctx context.Context, now time.Time) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM insider_article_view_receipts WHERE expires_at<$1`, now)
	return err
}
