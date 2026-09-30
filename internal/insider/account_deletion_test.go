package insider

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestMemoryDeletionRetainsNamesWithoutProfileAttribution(t *testing.T) {
	testDeletionRetainsNamesWithoutProfileAttribution(t, NewMemoryStore())
}
func TestPostgresDeletionRetainsNamesWithoutProfileAttribution(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testDeletionRetainsNamesWithoutProfileAttribution(t, store)
}
func testDeletionRetainsNamesWithoutProfileAttribution(t *testing.T, store Store) {
	ctx := context.Background()
	person := randomUUID()
	other := randomUUID()
	now := time.Now().UTC()
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "deleted-attribution-" + randomID()
	publication.Authors = []Author{{PersonID: person, Name: "Original author", PublicID: "author-public", PhotoURL: "https://example.com/photo.jpg", ProfileURL: "https://example.com/author"}, {PersonID: other, Name: "Other author", PublicID: "other-public", PhotoURL: "https://example.com/other.jpg", ProfileURL: "https://example.com/other"}}
	publication.PublicAccessCredit = &PublicAccessCredit{PersonID: person, Name: "Original supporter", PublicID: "supporter-public", ProfileURL: "https://example.com/supporter"}
	publication.PublicAccessCredits = []PublicAccessCredit{*publication.PublicAccessCredit, {PersonID: other, Name: "Other supporter", ProfileURL: "https://example.com/other"}}
	publication.PublicAccessContributorCount = 2
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		defer pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID)
	}
	stale := clonePublication(publication)
	if err := store.BeginAccountDeletion(ctx, person, "wrong-event", now); err == nil {
		t.Fatal("mismatched deletion event accepted")
	}
	for i := 0; i < 2; i++ {
		if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		saved, err := store.GetByID(ctx, publication.ID)
		if err != nil {
			t.Fatal(err)
		}
		author := saved.Authors[0]
		if author.Name != "Original author" || author.PersonID != person || author.PhotoURL != "" || author.ProfileURL != "" || author.PublicID != "" {
			t.Fatalf("author attribution %#v", author)
		}
		if saved.Authors[1].ProfileURL == "" || saved.Authors[1].PhotoURL == "" {
			t.Fatal("other author changed")
		}
		if saved.PublicAccessCredit.Name != "Original supporter" || saved.PublicAccessCredit.ProfileURL != "" || saved.PublicAccessCredit.PublicID != "" || saved.PublicAccessCredits[0].ProfileURL != "" || saved.PublicAccessCredits[1].ProfileURL == "" || saved.PublicAccessContributorCount != 2 {
			t.Fatalf("credit attribution %#v", saved.PublicAccessCredits)
		}
	}
	check()
	// A stale editor/import snapshot must not restore removed links or photos.
	if err := store.Save(ctx, stale); err != nil {
		t.Fatal(err)
	}
	check()
	if pg, ok := store.(*PostgresStore); ok {
		var requested time.Time
		var complete *time.Time
		if err := pg.pool.QueryRow(ctx, `SELECT requested_at,completed_at FROM insider_account_deletions WHERE person_id=$1`, person).Scan(&requested, &complete); err != nil || !requested.Equal(now.Truncate(time.Microsecond)) || complete != nil {
			t.Fatalf("deletion incorrectly acknowledged or replay changed timestamp: %v %v %v", requested, complete, err)
		}
	}
}
