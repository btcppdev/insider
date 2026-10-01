package insider

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestServiceClosureRetention(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			var pg *PostgresStore
			ctx := context.Background()
			if backend == "postgres" {
				url := os.Getenv("INSIDER_TEST_DATABASE_URL")
				if url == "" {
					t.Skip("INSIDER_TEST_DATABASE_URL is not set")
				}
				var err error
				pg, err = OpenPostgres(ctx, url)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { pg.Close() }()
				if err = pg.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err = pg.pool.Exec(ctx, `TRUNCATE insider_service_closure`); err != nil {
					t.Fatal(err)
				}
				defer func() { pg.pool.Exec(ctx, `TRUNCATE insider_service_closure`) }()
				store = pg
			}
			now := time.Now().UTC().Truncate(time.Second)
			cutoff := now.Add(time.Hour)
			status := ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &cutoff}
			if err := store.SaveServiceClosure(ctx, status, now); err != nil {
				t.Fatal(err)
			}
			newer := ServiceClosure{Service: "insider", AsOf: now.Add(time.Second)}
			if err := store.SaveServiceClosure(ctx, newer, newer.AsOf); !errors.Is(err, ErrClosureConflict) {
				t.Fatal("erased date", err)
			}
			older := newer
			older.AsOf = now.Add(-time.Second)
			if err := store.SaveServiceClosure(ctx, older, now); err != nil {
				t.Fatal("out of order response", err)
			}
			foreign := status
			foreign.Service = "alerts"
			if err := store.SaveServiceClosure(ctx, foreign, now); !errors.Is(err, ErrServiceClosure) {
				t.Fatal("foreign service", err)
			}
			if pg != nil {
				for _, query := range []string{`DELETE FROM insider_service_closure`, `UPDATE insider_service_closure SET closes_at=NULL`, `UPDATE insider_service_closure SET as_of=as_of-interval '1 hour'`} {
					if _, err := pg.pool.Exec(ctx, query); err == nil {
						t.Fatal("mutable evidence", query)
					}
				}
				pg.Close()
				var err error
				pg, err = OpenPostgres(ctx, os.Getenv("INSIDER_TEST_DATABASE_URL"))
				if err != nil {
					t.Fatal(err)
				}
				store = pg
			}
			got, err := store.ServiceClosure(ctx)
			if err != nil || got == nil || got.ClosesAt == nil || !got.ClosesAt.Equal(cutoff) {
				t.Fatal("lost cutoff", got, err)
			}
			*got.ClosesAt = now
			got, err = store.ServiceClosure(ctx)
			if err != nil || !got.ClosesAt.Equal(cutoff) {
				t.Fatal("caller mutated stored value", got, err)
			}
		})
	}
}
