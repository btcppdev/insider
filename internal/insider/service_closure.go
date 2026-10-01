package insider

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrClosureConflict = errors.New("verified Insider closure timing cannot be reversed")
var ErrServiceClosed = errors.New("Insider Edition has closed; new subscriptions and publishing are unavailable")

func requireOpenServiceTx(ctx context.Context, tx pgx.Tx, now time.Time) error {
	var closed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at<=$1)`, now).Scan(&closed); err != nil {
		return err
	}
	if closed {
		return ErrServiceClosed
	}
	return nil
}

func closureEffective(status *ServiceClosure, now time.Time) bool {
	return status != nil && status.ClosesAt != nil && !now.Before(*status.ClosesAt)
}

func (server *Server) rejectClosedPurchase(w http.ResponseWriter, r *http.Request) bool {
	status, err := server.store.ServiceClosure(r.Context())
	if err != nil {
		server.internalError(w, err)
		return true
	}
	if closureEffective(status, time.Now()) {
		http.Error(w, "Insider Edition has closed. New purchases and subscriptions are unavailable. Contact inbox@btcpp.dev for help with unused prepaid time.", http.StatusGone)
		return true
	}
	return false
}

func validateClosure(status ServiceClosure, now time.Time) error {
	if status.Service != "insider" || status.AsOf.IsZero() || status.AsOf.After(now.Add(30*time.Second)) || now.Sub(status.AsOf) > 5*time.Minute || (status.ClosesAt != nil && (status.ClosesAt.IsZero() || status.ClosesAt.Nanosecond() != 0)) {
		return ErrServiceClosure
	}
	return nil
}

func copyClosure(status *ServiceClosure) *ServiceClosure {
	if status == nil {
		return nil
	}
	out := *status
	if status.ClosesAt != nil {
		at := *status.ClosesAt
		out.ClosesAt = &at
	}
	return &out
}

func (store *MemoryStore) SaveServiceClosure(_ context.Context, status ServiceClosure, now time.Time) error {
	if err := validateClosure(status, now); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	old := store.serviceClosure
	if old != nil {
		if old.AsOf.After(status.AsOf) {
			return nil
		}
		if old.ClosesAt != nil && (status.ClosesAt == nil || !old.ClosesAt.Equal(*status.ClosesAt)) {
			return ErrClosureConflict
		}
	}
	store.serviceClosure = copyClosure(&status)
	return nil
}

func (store *MemoryStore) ServiceClosure(_ context.Context) (*ServiceClosure, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	return copyClosure(store.serviceClosure), nil
}

func (store *PostgresStore) SaveServiceClosure(ctx context.Context, status ServiceClosure, now time.Time) error {
	if err := validateClosure(status, now); err != nil {
		return err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Serialize the first insert as well as updates to the singleton.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(724991820)`); err != nil {
		return err
	}
	var observed time.Time
	var cutoff *time.Time
	err = tx.QueryRow(ctx, `SELECT as_of,closes_at FROM insider_service_closure WHERE singleton=true`).Scan(&observed, &cutoff)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if observed.After(status.AsOf) {
			return nil
		}
		if cutoff != nil && (status.ClosesAt == nil || !cutoff.Equal(*status.ClosesAt)) {
			return ErrClosureConflict
		}
	}
	if _, err = tx.Exec(ctx, `INSERT INTO insider_service_closure(singleton,as_of,closes_at) VALUES(true,$1,$2) ON CONFLICT(singleton) DO UPDATE SET as_of=excluded.as_of,closes_at=excluded.closes_at`, status.AsOf, status.ClosesAt); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) ServiceClosure(ctx context.Context) (*ServiceClosure, error) {
	out := &ServiceClosure{Service: "insider"}
	err := store.pool.QueryRow(ctx, `SELECT as_of,closes_at FROM insider_service_closure WHERE singleton=true`).Scan(&out.AsOf, &out.ClosesAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return out, err
}

func (server *Server) runServiceClosure(ctx context.Context) {
	client := &ClosureClient{BaseURL: server.config.BitcoinPlusPlus, HTTPClient: server.httpClient}
	for ctx.Err() == nil {
		status, err := client.ServiceClosure(ctx, "insider", time.Now().UTC())
		if err == nil {
			err = server.store.SaveServiceClosure(ctx, *status, time.Now().UTC())
		}
		if err != nil && ctx.Err() == nil {
			server.logger.Print("service closure refresh failed; retaining verified timing")
		}
		timer := time.NewTimer(time.Minute)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
