package insider

import (
	"context"
	"sort"
	"time"
)

type AccountDeletionJob struct {
	PersonID     string
	EventID      string
	RequestedAt  time.Time
	AvailableAt  time.Time
	Attempts     int
	LocalCleaned bool
	CompletedAt  *time.Time
}

func (store *MemoryStore) PendingAccountDeletions(_ context.Context, now time.Time, maximum int) ([]AccountDeletionJob, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	jobs := []AccountDeletionJob{}
	if maximum <= 0 {
		return jobs, nil
	}
	for _, job := range store.accountDeletionJobs {
		if !job.LocalCleaned && !job.AvailableAt.After(now) {
			jobs = append(jobs, *job)
		}
	}
	sort.Slice(jobs, func(i, j int) bool {
		if jobs[i].AvailableAt.Equal(jobs[j].AvailableAt) {
			return jobs[i].PersonID < jobs[j].PersonID
		}
		return jobs[i].AvailableAt.Before(jobs[j].AvailableAt)
	})
	if len(jobs) > maximum {
		jobs = jobs[:maximum]
	}
	return jobs, nil
}
func (store *MemoryStore) RetryAccountDeletion(_ context.Context, personID string, availableAt time.Time) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	if job := store.accountDeletionJobs[personID]; job != nil && !job.LocalCleaned {
		job.Attempts++
		job.AvailableAt = availableAt.UTC()
	}
	return nil
}
func (store *PostgresStore) PendingAccountDeletions(ctx context.Context, now time.Time, maximum int) ([]AccountDeletionJob, error) {
	if maximum <= 0 {
		return []AccountDeletionJob{}, nil
	}
	rows, err := store.pool.Query(ctx, `SELECT person_id,event_id,requested_at,cleanup_available_at,cleanup_attempts FROM insider_account_deletions WHERE local_cleaned_at IS NULL AND completed_at IS NULL AND cleanup_available_at<=$1 ORDER BY cleanup_available_at,person_id LIMIT $2`, now, maximum)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []AccountDeletionJob{}
	for rows.Next() {
		var job AccountDeletionJob
		if err := rows.Scan(&job.PersonID, &job.EventID, &job.RequestedAt, &job.AvailableAt, &job.Attempts); err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}
func (store *PostgresStore) RetryAccountDeletion(ctx context.Context, personID string, availableAt time.Time) error {
	_, err := store.pool.Exec(ctx, `UPDATE insider_account_deletions SET cleanup_attempts=cleanup_attempts+1,cleanup_available_at=$2 WHERE person_id=$1 AND local_cleaned_at IS NULL AND completed_at IS NULL`, personID, availableAt.UTC())
	return err
}

// Repetition is safe: local erasure is idempotent and serialized per person.
// Separate processes may retry the same job; stale failures cannot revive a
// cleaned job. Local cleanup is never equivalent to remote erasure completion.
func (server *Server) processAccountDeletionRecovery(ctx context.Context, now time.Time, maximum int) {
	jobs, err := server.store.PendingAccountDeletions(ctx, now, maximum)
	if err != nil {
		server.logger.Printf("load pending account cleanup failed")
		return
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := server.store.BeginAccountDeletion(cleanupCtx, job.PersonID, job.EventID, job.RequestedAt)
		cancel()
		if err != nil {
			if retryErr := server.store.RetryAccountDeletion(ctx, job.PersonID, now.Add(deliveryRetryDelay(job.Attempts+1))); retryErr != nil {
				server.logger.Printf("schedule account cleanup retry failed")
			}
			continue
		}
		select {
		case server.transactionalWake <- struct{}{}:
		default:
		}
	}
}
func (server *Server) runAccountDeletionRecovery(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		server.processAccountDeletionRecovery(ctx, time.Now().UTC(), 25)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
