package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

type MailerSuppression struct {
	JobKey         string
	AvailableAt    time.Time
	AcknowledgedAt *time.Time
	Attempts       int
	LastError      string
}

func campaignJobKey(deliveryID, subscriberID string) string {
	return "insider:campaign:" + deliveryID + ":" + subscriberID
}

func (store *MemoryStore) queueCampaignSuppressionLocked(delivery *Delivery) {
	audience := store.campaignAudiences[delivery.ID]
	if audience == nil {
		return
	}
	for _, recipient := range audience.Recipients {
		key := campaignJobKey(delivery.ID, recipient.SubscriberID)
		if store.mailerSuppressions[key] == nil {
			store.mailerSuppressions[key] = &MailerSuppression{JobKey: key, AvailableAt: time.Now().UTC()}
		}
	}
}
func (store *MemoryStore) PendingMailerSuppressions(_ context.Context, now time.Time, limit int) ([]MailerSuppression, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	var result []MailerSuppression
	for _, job := range store.mailerSuppressions {
		if job.AcknowledgedAt == nil && !job.AvailableAt.After(now) && len(result) < limit {
			result = append(result, *job)
		}
	}
	return result, nil
}
func (store *MemoryStore) FinishMailerSuppression(_ context.Context, key string, now time.Time, failure string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	job := store.mailerSuppressions[key]
	if job == nil {
		return ErrNotFound
	}
	if job.AcknowledgedAt != nil {
		return nil
	}
	job.Attempts++
	job.LastError = boundedError(failure)
	if failure == "" {
		job.AcknowledgedAt = &now
	} else {
		job.AvailableAt = now.Add(deliveryRetryDelay(job.Attempts))
	}
	return nil
}
func (store *PostgresStore) PendingMailerSuppressions(ctx context.Context, now time.Time, limit int) ([]MailerSuppression, error) {
	rows, err := store.pool.Query(ctx, `SELECT job_key,available_at,attempts,last_error FROM insider_mailer_suppressions WHERE acknowledged_at IS NULL AND available_at<=$1 ORDER BY available_at,job_key LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []MailerSuppression
	for rows.Next() {
		var job MailerSuppression
		if err = rows.Scan(&job.JobKey, &job.AvailableAt, &job.Attempts, &job.LastError); err != nil {
			return nil, err
		}
		result = append(result, job)
	}
	return result, rows.Err()
}
func (store *PostgresStore) FinishMailerSuppression(ctx context.Context, key string, now time.Time, failure string) error {
	// Concurrent sends are safe: the mailer operation is an immutable tombstone.
	// A late failed response cannot overwrite a successful acknowledgement.
	_, err := store.pool.Exec(ctx, `UPDATE insider_mailer_suppressions SET attempts=attempts+1,last_error=$3,acknowledged_at=CASE WHEN $3='' THEN $2::timestamptz ELSE NULL END,available_at=$2::timestamptz + interval '30 seconds' WHERE job_key=$1 AND acknowledged_at IS NULL`, key, now, boundedError(failure))
	return err
}
func (server *Server) processMailerSuppressions(ctx context.Context, maximum int) {
	mailer := server.publisher.Mailer
	if mailer == nil || mailer.Validate() != nil || maximum <= 0 {
		return
	}
	jobs, err := server.store.PendingMailerSuppressions(ctx, time.Now().UTC(), maximum)
	if err != nil {
		server.logger.Printf("load mailer cancellations: %v", err)
		return
	}
	for _, job := range jobs {
		body, _ := json.Marshal(struct {
			Scope string `json:"scope"`
			Key   string `json:"key"`
		}{"job", job.JobKey})
		_, err := mailer.request(ctx, http.MethodPut, "/suppression", body)
		failure := ""
		if err != nil {
			failure = err.Error()
		}
		if err := server.store.FinishMailerSuppression(ctx, job.JobKey, time.Now().UTC(), failure); err != nil {
			server.logger.Printf("record mailer cancellation: %v", err)
		}
	}
}
