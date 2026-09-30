package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"time"
)

// MailerErasure is independently acknowledged: stopping delivery does not prove
// that the remote queue has removed message content.
type MailerErasure struct {
	JobKey         string
	AvailableAt    time.Time
	AcknowledgedAt *time.Time
	Attempts       int
	LastError      string
}

func (store *MemoryStore) PendingMailerErasures(_ context.Context, now time.Time, limit int) ([]MailerErasure, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	var result []MailerErasure
	for _, job := range store.mailerErasures {
		if job.AcknowledgedAt == nil && !job.AvailableAt.After(now) && len(result) < limit {
			result = append(result, *job)
		}
	}
	return result, nil
}
func (store *MemoryStore) FinishMailerErasure(_ context.Context, key string, now time.Time, failure string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	job := store.mailerErasures[key]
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
func (store *PostgresStore) PendingMailerErasures(ctx context.Context, now time.Time, limit int) ([]MailerErasure, error) {
	rows, err := store.pool.Query(ctx, `SELECT job_key,available_at,attempts,last_error FROM insider_mailer_erasures WHERE acknowledged_at IS NULL AND available_at<=$1 ORDER BY available_at,job_key LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []MailerErasure
	for rows.Next() {
		var job MailerErasure
		if err = rows.Scan(&job.JobKey, &job.AvailableAt, &job.Attempts, &job.LastError); err != nil {
			return nil, err
		}
		result = append(result, job)
	}
	return result, rows.Err()
}
func (store *PostgresStore) FinishMailerErasure(ctx context.Context, key string, now time.Time, failure string) error {
	// Concurrent sends are safe: the mailer operation is an immutable tombstone.
	// A late failed response cannot overwrite a successful acknowledgement.
	_, err := store.pool.Exec(ctx, `UPDATE insider_mailer_erasures SET attempts=attempts+1,last_error=$3,acknowledged_at=CASE WHEN $3='' THEN $2::timestamptz ELSE NULL END,available_at=$2::timestamptz + interval '30 seconds' WHERE job_key=$1 AND acknowledged_at IS NULL`, key, now, boundedError(failure))
	return err
}
func (server *Server) processMailerErasures(ctx context.Context, maximum int) {
	mailer := server.publisher.Mailer
	if mailer == nil || mailer.Validate() != nil || maximum <= 0 {
		return
	}
	jobs, err := server.store.PendingMailerErasures(ctx, time.Now().UTC(), maximum)
	if err != nil {
		server.logger.Printf("load mailer erasures: %v", err)
		return
	}
	for _, job := range jobs {
		body, _ := json.Marshal(struct {
			Scope string `json:"scope"`
			Key   string `json:"key"`
		}{"job", job.JobKey})
		_, err := mailer.request(ctx, http.MethodPut, "/erasure", body)
		failure := ""
		if err != nil {
			failure = err.Error()
		}
		if err := server.store.FinishMailerErasure(ctx, job.JobKey, time.Now().UTC(), failure); err != nil {
			server.logger.Printf("record mailer erasure: %v", err)
		}
	}
}
