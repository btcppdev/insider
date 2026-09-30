package insider

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestPostgresLegacyImportContactErasure(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"pending_identity", "resolved", "expired"} {
		person := randomUUID()
		subscriber, err := store.GetOrCreateSubscriber(ctx, person+"@example.com", person)
		if err != nil {
			t.Fatal(err)
		}
		ref := "legacy-erasure-" + randomUUID()
		now := time.Now().UTC().Truncate(time.Second)
		through := now.AddDate(1, 0, 0)
		var grantID *string
		var resolvedAt *time.Time
		resolvedPerson, resolvedBy := "", ""
		if state == "resolved" {
			grant := &AccessGrant{PersonID: person, Benefit: BenefitMembership, SourceKind: AccessSourceLegacyImport, SourceReference: ref, PolicyKey: AccessPolicySubstackImport, StartsAt: now, EndsAt: &through, CreatedBy: "importer", Reason: "Reviewed legacy membership"}
			_, err := store.CreatePolicyAccessGrant(ctx, grant)
			if err != nil {
				t.Fatal(err)
			}
			grantID = &grant.ID
			resolvedAt = &now
			resolvedPerson, resolvedBy = person, "importer"
		}
		insert := `INSERT INTO insider_legacy_membership_imports(source_reference,subscriber_id,email,plan,started_at,paid_through,source_sha256,imported_by,reason,state,person_id,access_grant_id,resolved_at,resolved_by) VALUES($1,$2::uuid,$3,'paid',$4,$5,decode(repeat('ab',32),'hex'),'importer','Reviewed import',$6,$7,$8::uuid,$9,$10)`
		args := []any{ref, subscriber.ID, subscriber.Email, now, through, state, resolvedPerson, grantID, resolvedAt, resolvedBy}
		if _, err := store.pool.Exec(ctx, insert, args...); err != nil {
			t.Fatal(err)
		}
		var original string
		if err := store.pool.QueryRow(ctx, `SELECT (to_jsonb(i)-'email')::text FROM insider_legacy_membership_imports i WHERE source_reference=$1`, ref).Scan(&original); err != nil {
			t.Fatal(err)
		}
		// Neither contact erasure nor unrelated audit changes are permitted yet.
		if _, err := store.pool.Exec(ctx, `UPDATE insider_legacy_membership_imports SET email='' WHERE source_reference=$1`, ref); err == nil {
			t.Fatal("live import contact erased without deletion")
		}
		for i := 0; i < 2; i++ {
			if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now); err != nil {
				t.Fatal(err)
			}
		}
		var email, remaining string
		if err := store.pool.QueryRow(ctx, `SELECT email::text,(to_jsonb(i)-'email')::text FROM insider_legacy_membership_imports i WHERE source_reference=$1`, ref).Scan(&email, &remaining); err != nil || email != "" || remaining != original {
			t.Fatalf("%s erasure changed evidence or retained email: %q %v", state, email, err)
		}
		for _, query := range []string{
			`UPDATE insider_legacy_membership_imports SET email='restored@example.com' WHERE source_reference=$1`,
			`UPDATE insider_legacy_membership_imports SET reason='rewritten' WHERE source_reference=$1`,
			`UPDATE insider_legacy_membership_imports SET state='expired' WHERE source_reference=$1`,
			`DELETE FROM insider_legacy_membership_imports WHERE source_reference=$1`,
		} {
			// Setting expired to itself is a harmless replay of the redacted row.
			if state == "expired" && query == `UPDATE insider_legacy_membership_imports SET state='expired' WHERE source_reference=$1` {
				continue
			}
			if _, err := store.pool.Exec(ctx, query, ref); err == nil {
				t.Fatal("erased import was mutated")
			}
		}
		args[0] = "late-" + ref
		if _, err := store.pool.Exec(ctx, insert, args...); err == nil {
			t.Fatal("late import restored deleted email")
		}
	}
}
