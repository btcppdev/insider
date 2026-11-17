package insider

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each test owns its schema. Public holds extensions only; the application
// migration table is created explicitly so an old public test schema cannot
// cause this test to skip its own migrations.
func openTestPostgres(t *testing.T, ctx context.Context, databaseURL string) (*PostgresStore, error) {
	t.Helper()
	admin, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	defer admin.Close()
	for _, extension := range []string{"pgcrypto", "pg_trgm", "citext"} {
		if _, err := admin.pool.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS "+pgx.Identifier{extension}.Sanitize()+" WITH SCHEMA public"); err != nil {
			return nil, err
		}
	}
	schema := "insider_test_" + randomID()
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.pool.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		return nil, err
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		connection, err := OpenPostgres(cleanup, databaseURL)
		if err != nil {
			t.Error("open schema cleanup", err)
			return
		}
		defer connection.Close()
		if _, err := connection.pool.Exec(cleanup, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error("clean test schema", err)
		}
	})
	if _, err := admin.pool.Exec(ctx, "CREATE TABLE "+quoted+".insider_schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"); err != nil {
		return nil, err
	}
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	config.MaxConns = 10
	config.ConnConfig.RuntimeParams["search_path"] = quoted + ", public"
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	store := &PostgresStore{pool: pool}
	t.Cleanup(store.Close)
	return store, nil
}
