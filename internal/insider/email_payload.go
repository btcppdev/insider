package insider

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func validEmailPayload(payload json.RawMessage) bool {
	var object map[string]json.RawMessage
	return json.Unmarshal(payload, &object) == nil && len(object) > 0
}

// FreezeEmailPayload persists the exact outbound campaign before external I/O.
// A reclaimed or canceled lease cannot authorize a send. Subsequent attempts
// recover the first snapshot, even if the publication or signing secret changed.
func (store *MemoryStore) FreezeEmailPayload(_ context.Context, claim *Delivery, payload json.RawMessage) (json.RawMessage, error) {
	if claim == nil || !validEmailPayload(payload) {
		return nil, errors.New("email payload and claim are required")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, stored := range store.deliveries[claim.PublicationID] {
		if stored.ID != claim.ID {
			continue
		}
		if !emailPayloadLeaseMatches(stored, claim, time.Now().UTC()) {
			return nil, ErrNotFound
		}
		if !validEmailPayload(stored.Payload) {
			stored.Payload = append(json.RawMessage(nil), payload...)
			stored.UpdatedAt = time.Now().UTC()
		}
		return append(json.RawMessage(nil), stored.Payload...), nil
	}
	return nil, ErrNotFound
}

func emailPayloadLeaseMatches(stored, claim *Delivery, now time.Time) bool {
	return stored.Destination == DestinationEmail && stored.Status == DeliveryProcessing && stored.LeasedBy != "" && stored.LeasedBy == claim.LeasedBy && stored.Attempts == claim.Attempts && stored.LeaseUntil != nil && stored.LeaseUntil.After(now) && stored.IdempotencyKey == claim.IdempotencyKey
}

func (store *PostgresStore) FreezeEmailPayload(ctx context.Context, claim *Delivery, payload json.RawMessage) (json.RawMessage, error) {
	if claim == nil || !validEmailPayload(payload) {
		return nil, errors.New("email payload and claim are required")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var stored Delivery
	err = tx.QueryRow(ctx, `SELECT destination,status,leased_by,attempts,lease_until,idempotency_key,payload FROM insider_deliveries WHERE id=$1::uuid AND publication_id=$2::uuid FOR UPDATE`, claim.ID, claim.PublicationID).Scan(&stored.Destination, &stored.Status, &stored.LeasedBy, &stored.Attempts, &stored.LeaseUntil, &stored.IdempotencyKey, &stored.Payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if !emailPayloadLeaseMatches(&stored, claim, time.Now().UTC()) {
		return nil, ErrNotFound
	}
	if !validEmailPayload(stored.Payload) {
		stored.Payload = append(json.RawMessage(nil), payload...)
		_, err = tx.Exec(ctx, `UPDATE insider_deliveries SET payload=$2::jsonb,updated_at=now() WHERE id=$1::uuid`, claim.ID, payload)
		if err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	return stored.Payload, nil
}
