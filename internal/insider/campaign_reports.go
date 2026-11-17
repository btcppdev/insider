package insider

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Claim report checks independently of publication, so provider results arrive
// even when nobody opens Studio. Late complaints continue to be polled daily.
func (s *MemoryStore) DueCampaignReports(_ context.Context, now time.Time) ([]*Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.campaignReportAfter == nil {
		s.campaignReportAfter = map[string]time.Time{}
	}
	var out []*Delivery
	for _, deliveries := range s.deliveries {
		for _, d := range deliveries {
			if d.Destination == DestinationEmail && d.ExternalID != "" && (d.Status == DeliveryAccepted || d.Status == DeliveryPublished || d.Status == DeliveryCanceled) && !s.campaignReportAfter[d.ID].After(now) {
				out = append(out, cloneDelivery(d))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	if len(out) > 20 {
		out = out[:20]
	}
	for _, d := range out {
		s.campaignReportAfter[d.ID] = now.Add(reportInterval(d.CreatedAt, now))
	}
	return out, nil
}

func reportInterval(created, now time.Time) time.Duration {
	if now.Sub(created) > 30*24*time.Hour {
		return 24 * time.Hour
	}
	return 5 * time.Minute
}

func (s *PostgresStore) DueCampaignReports(ctx context.Context, now time.Time) ([]*Delivery, error) {
	rows, err := s.pool.Query(ctx, `WITH due AS (
 SELECT id FROM insider_deliveries WHERE destination='email' AND external_id<>'' AND status IN('accepted','published','canceled') AND report_after<=$1
 ORDER BY report_after,id FOR UPDATE SKIP LOCKED LIMIT 20)
 UPDATE insider_deliveries d SET report_after=$1+CASE WHEN d.created_at<$1-interval '30 days' THEN interval '1 day' ELSE interval '5 minutes' END FROM due WHERE d.id=due.id
 RETURNING d.id::text,d.publication_id::text,d.destination,d.status,d.external_id,d.attempts,d.last_error,d.idempotency_key,d.available_at,d.lease_until,d.leased_by,d.max_attempts,d.completed_at,d.payload,d.created_at,d.updated_at`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deliveries []*Delivery
	for rows.Next() {
		delivery, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, delivery)
	}
	return deliveries, rows.Err()
}

func (s *MemoryStore) MergeMailerResults(_ context.Context, next []directMailerResult) ([]directMailerResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mailerResults == nil {
		s.mailerResults = map[string]directMailerResult{}
	}
	merged := make([]directMailerResult, len(next))
	for i, r := range next {
		v, err := mergeCampaignResult(s.mailerResults[r.JobKey], &r, r.JobKey)
		if err != nil {
			return nil, err
		}
		merged[i] = v
	}
	for _, r := range merged {
		s.mailerResults[r.JobKey] = r
	}
	return merged, nil
}

func (s *PostgresStore) MergeMailerResults(ctx context.Context, next []directMailerResult) ([]directMailerResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// Stable order also prevents deadlocks between overlapping report batches.
	ordered := append([]directMailerResult(nil), next...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].JobKey < ordered[j].JobKey })
	merged := make([]directMailerResult, 0, len(next))
	for _, r := range ordered {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "insider-result:"+r.JobKey); err != nil {
			return nil, err
		}
		var raw []byte
		var old directMailerResult
		err = tx.QueryRow(ctx, `SELECT result FROM insider_mailer_results WHERE job_key=$1`, r.JobKey).Scan(&raw)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			if err = json.Unmarshal(raw, &old); err != nil {
				return nil, err
			}
		}
		v, err := mergeCampaignResult(old, &r, r.JobKey)
		if err != nil {
			return nil, err
		}
		raw, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO insider_mailer_results(job_key,result) VALUES($1,$2) ON CONFLICT(job_key) DO UPDATE SET result=excluded.result`, r.JobKey, raw); err != nil {
			return nil, err
		}
		merged = append(merged, v)
	}
	return merged, tx.Commit(ctx)
}

func (s *Server) runCampaignReports(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		s.processCampaignReports(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (s *Server) processCampaignReports(ctx context.Context) {
	if s.publisher.Mailer == nil || s.publisher.Mailer.Validate() != nil {
		return
	}
	deliveries, err := s.store.DueCampaignReports(ctx, time.Now().UTC())
	if err != nil {
		s.logger.Printf("campaign result claims: %v", err)
		return
	}
	for _, d := range deliveries {
		s.refreshCampaignStats(ctx, d.PublicationID, []*Delivery{d})
	}
}
