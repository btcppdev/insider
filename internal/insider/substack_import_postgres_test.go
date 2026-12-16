package insider

import (
	"context"
	"os"
	"testing"
	"time"
)

func substackImportTestPlan(t *testing.T) *SubstackImportPlan {
	t.Helper()
	path := writeSubstackTestExport(t, map[string]string{
		"posts.csv":       "post_id,slug,title,type,audience,post_date\n123,legacy-story,Legacy story,newsletter,everyone,2026-09-01T10:00:00Z\n",
		"posts/123.html":  "<p>Original story.</p>",
		"subscribers.csv": "Email,Type,Start date,Expiration date,Status\npaid@example.test,Monthly Subscriber,2026-09-01T10:00:00Z,2099-01-01T00:00:00Z,active\nexisting@example.test,Free,2026-09-01T10:00:00Z,,active\nnew@example.test,Free,2026-09-01T10:00:00Z,,active\n",
	}, true)
	config := substackDryRunConfig()
	config.DefaultAuthor = &Author{Name: "Guest writer", LegacyID: "substack:guest-writer"}
	plan, err := BuildSubstackImportPlan(context.Background(), path, config, time.Now().UTC())
	if err != nil || plan.Blocking() {
		t.Fatalf("build: %v %+v", err, plan)
	}
	return plan
}

func importTestStore(t *testing.T) (*PostgresStore, context.Context) {
	t.Helper()
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := openTestPostgres(t, ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return store, ctx
}

func TestPostgresSubstackReconcileApplyAndVerifiedAccess(t *testing.T) {
	store, ctx := importTestStore(t)
	plan := substackImportTestPlan(t)
	existing, err := store.GetOrCreateSubscriber(ctx, "existing@example.test", "existing-person")
	if err != nil {
		t.Fatal(err)
	}
	pause := time.Now().UTC().AddDate(1, 0, 0)
	if _, err := store.pool.Exec(ctx, `UPDATE insider_subscribers SET paused_until=$2 WHERE id=$1::uuid`, existing.ID, pause); err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE insider_subscription_preferences SET status='unsubscribed',unsubscribed_at=now(),source='reader' WHERE subscriber_id=$1::uuid`, existing.ID); err != nil {
		t.Fatal(err)
	}
	var before string
	if err := store.pool.QueryRow(ctx, `SELECT jsonb_agg(to_jsonb(p) ORDER BY stream)::text FROM insider_subscription_preferences p WHERE subscriber_id=$1::uuid`, existing.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	result, err := store.ImportSubstack(ctx, plan, "test-operator", "", false)
	if err != nil || result.PostsCreated != 1 || result.SubscribersCreated != 2 || result.SubscribersMatched != 1 || result.LegacyMembershipsPending != 1 {
		t.Fatalf("reconcile: %+v %v", result, err)
	}
	var count int
	for _, table := range []string{"insider_import_records", "insider_publications", "insider_legacy_membership_imports"} {
		if err := store.pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("reconcile leaked %s: %d %v", table, count, err)
		}
	}
	if _, err := store.ImportSubstack(ctx, plan, "test-operator", "wrong-digest", true); err == nil {
		t.Fatal("unreviewed apply succeeded")
	}
	result, err = store.ImportSubstack(ctx, plan, "test-operator", plan.Digest(), true)
	if err != nil || result.PostsCreated != 1 || result.LegacyMembershipsPending != 1 {
		t.Fatalf("apply: %+v %v", result, err)
	}
	var after string
	if err := store.pool.QueryRow(ctx, `SELECT jsonb_agg(to_jsonb(p) ORDER BY stream)::text FROM insider_subscription_preferences p WHERE subscriber_id=$1::uuid`, existing.ID).Scan(&after); err != nil || before != after {
		t.Fatal("changed existing preferences", err)
	}
	var preservedPause time.Time
	if err := store.pool.QueryRow(ctx, `SELECT paused_until FROM insider_subscribers WHERE id=$1::uuid`, existing.ID).Scan(&preservedPause); err != nil || !preservedPause.Equal(pause.Truncate(time.Microsecond)) {
		t.Fatal("changed pause", err)
	}
	for _, table := range []string{"insider_delivery_events", "insider_transactional_email_outbox", "insider_campaign_audiences", "insider_access_grants"} {
		if err := store.pool.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("import queued or granted %s: %d %v", table, count, err)
		}
	}
	if _, err := store.GetOrCreateSubscriber(ctx, "paid@example.test", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_access_grants`).Scan(&count); err != nil || count != 0 {
		t.Fatal("unverified email received access", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := store.GetOrCreateSubscriber(ctx, "paid@example.test", "verified-person"); err != nil {
			t.Fatal(err)
		}
	}
	var end time.Time
	if err := store.pool.QueryRow(ctx, `SELECT count(*),max(ends_at) FROM insider_access_grants WHERE person_id='verified-person'`).Scan(&count, &end); err != nil || count != 1 || end.UTC().Format(time.RFC3339) != "2099-01-01T00:00:00Z" {
		t.Fatal("term was duplicated or changed", count, end, err)
	}
	if _, err := store.GetOrCreateSubscriber(ctx, "paid@example.test", "wrong-person"); err == nil {
		t.Fatal("another account claimed membership")
	}
	result, err = store.ImportSubstack(ctx, plan, "test-operator", plan.Digest(), true)
	if err != nil || result.PostsReplayed != 1 || result.SubscribersReplayed != 3 || result.LegacyMembershipsRecorded != 0 {
		t.Fatalf("replay: %+v %v", result, err)
	}
	if err := store.BeginAccountDeletion(ctx, "verified-person", "account-deleted:verified-person", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ImportSubstack(ctx, plan, "test-operator", plan.Digest(), true); err != nil {
		t.Fatal("replay after erasure", err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_subscribers WHERE email='paid@example.test'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("replay restored erased contact", err)
	}
	if _, err := store.GetOrCreateSubscriber(ctx, "paid@example.test", "verified-person"); err != ErrAccountDeleted {
		t.Fatal("deleted account regained access", err)
	}
}

func TestPostgresSubstackConflictsRollback(t *testing.T) {
	store, ctx := importTestStore(t)
	plan := substackImportTestPlan(t)
	p := *plan.Posts[0].Publication
	if err := savePublication(ctx, store.pool, &p); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ImportSubstack(ctx, plan, "test-operator", plan.Digest(), true); err == nil {
		t.Fatal("silently overwrote a slug collision")
	}
	var count int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_import_records`).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial collision import", err)
	}
	plan.Posts = nil
	if _, err := store.ImportSubstack(ctx, plan, "test-operator", plan.Digest(), true); err != nil {
		t.Fatal(err)
	}
	plan.Subscribers[2].SourceChecksum[0] ^= 1
	if _, err := store.ImportSubstack(ctx, plan, "test-operator", plan.Digest(), true); err == nil {
		t.Fatal("changed source silently replayed")
	}
}
