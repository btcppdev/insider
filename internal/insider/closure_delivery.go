package insider

import (
	"context"
	"time"
)

// ReconcileClosureDeliveries retains the outbox and queues irreversible mailer
// suppression. Repeated bounded passes also catch work frozen during closure.
func (s *MemoryStore) ReconcileClosureDeliveries(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !closureEffective(s.serviceClosure, now) {
		return nil
	}
	count := 0
	for _, deliveries := range s.deliveries {
		for _, d := range deliveries {
			if d.Status == DeliveryCanceled || (d.Destination != DestinationEmail && (d.Status == DeliveryPublished || d.Status == DeliveryAccepted)) {
				continue
			}
			if d.Destination == DestinationEmail {
				s.queueCampaignSuppressionLocked(d)
			}
			d.Status = DeliveryCanceled
			d.LeaseUntil = nil
			d.LeasedBy = ""
			d.UpdatedAt = now
			count++
			if count >= 100 {
				return nil
			}
		}
	}
	return nil
}

func (s *PostgresStore) ReconcileClosureDeliveries(ctx context.Context, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT id::text FROM insider_deliveries WHERE status<>'canceled' AND (destination='email' OR status NOT IN ('published','accepted')) AND EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at<=$1) ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 100`, now)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		// New statement after acquiring the lock sees concurrent audience freezes.
		if _, err = tx.Exec(ctx, `INSERT INTO insider_mailer_suppressions(job_key) SELECT 'insider:campaign:'||delivery_id::text||':'||subscriber_id::text FROM insider_campaign_audience_recipients WHERE delivery_id=$1::uuid ON CONFLICT(job_key) DO NOTHING`, id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO insider_delivery_events(delivery_id,from_status,to_status,attempt,detail) SELECT id,status,'canceled',attempts,'service permanently closed' FROM insider_deliveries WHERE id=$1::uuid`, id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE insider_deliveries SET status='canceled',lease_until=NULL,leased_by='',updated_at=$2 WHERE id=$1::uuid`, id, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
