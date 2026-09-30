package insider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestMemoryContributorProfileErasure(t *testing.T) {
	testContributorProfileErasure(t, NewMemoryStore())
}
func TestPostgresContributorProfileErasure(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testContributorProfileErasure(t, store)
}
func testContributorProfileErasure(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "contributor-erasure-" + randomUUID()
	publication.Access = AccessMembers
	publication.PublicAt = nil
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	campaign, err := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureOpenAccessCampaign(ctx, publication.ID, campaign); err != nil {
		t.Fatal(err)
	}
	person := randomUUID()
	event := OpenAccessContributionEvent{EventID: "contribution-" + person, PublicationID: publication.ID, Kind: OpenAccessSettled, Source: OpenAccessDirectFunding, SourceReference: "source-" + person, PersonID: person, AmountCents: 100, OccurredAt: time.Now().UTC(), PublicCredit: &PublicAccessCredit{PersonID: person, Name: "Retained supporter", PublicID: "public-" + person, ProfileURL: "https://example.com/" + person}}
	if _, _, err := store.ApplyOpenAccessEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	var before string
	if pg, ok := store.(*PostgresStore); ok {
		if err := pg.pool.QueryRow(ctx, `SELECT (to_jsonb(e)-'public_credit')::text FROM insider_open_access_contribution_events e WHERE event_id=$1`, event.EventID).Scan(&before); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	current, _, err := store.ApplyOpenAccessEvent(ctx, event)
	if err != nil || current.FundedCents != 100 || len(current.NamedContributors) != 1 {
		t.Fatalf("deleted contribution replay: %+v %v", current, err)
	}
	credit := current.NamedContributors[0]
	if credit.Name != event.PublicCredit.Name || credit.PublicID != "" || credit.ProfileURL != "" {
		t.Fatalf("credit not redacted: %+v", credit)
	}
	if event.PublicCredit.ProfileURL == "" {
		t.Fatal("caller-owned event was mutated")
	}
	conflict := cloneOpenAccessEvent(event)
	conflict.AmountCents++
	if _, _, err := store.ApplyOpenAccessEvent(ctx, conflict); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("amount conflict accepted: %v", err)
	}
	conflict = cloneOpenAccessEvent(event)
	conflict.PublicCredit.Name = "Changed name"
	if _, _, err := store.ApplyOpenAccessEvent(ctx, conflict); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("attribution name conflict accepted: %v", err)
	}
	late := cloneOpenAccessEvent(event)
	late.EventID += "-late"
	late.SourceReference += "-late"
	current, _, err = store.ApplyOpenAccessEvent(ctx, late)
	if err != nil || current.FundedCents != 200 {
		t.Fatalf("late payment failed: %+v %v", current, err)
	}
	for _, credit := range current.NamedContributors {
		if credit.Name != event.PublicCredit.Name || credit.ProfileURL != "" || credit.PublicID != "" {
			t.Fatalf("late payment restored profile: %+v", credit)
		}
	}
	if pg, ok := store.(*PostgresStore); ok {
		var after string
		var raw []byte
		if err := pg.pool.QueryRow(ctx, `SELECT (to_jsonb(e)-'public_credit')::text,public_credit FROM insider_open_access_contribution_events e WHERE event_id=$1`, event.EventID).Scan(&after, &raw); err != nil || before != after {
			t.Fatalf("contribution accounting changed: %v", err)
		}
		var stored PublicAccessCredit
		if err := json.Unmarshal(raw, &stored); err != nil || stored.Name != event.PublicCredit.Name || stored.PublicID != "" || stored.ProfileURL != "" {
			t.Fatalf("original profile snapshot retained: %s %v", raw, err)
		}
		for _, query := range []string{
			`UPDATE insider_open_access_contribution_events SET public_credit=public_credit||'{"profile_url":"https://example.com/restored"}'::jsonb WHERE event_id=$1`,
			`UPDATE insider_open_access_contribution_events SET amount_cents=amount_cents+1 WHERE event_id=$1`,
			`DELETE FROM insider_open_access_contribution_events WHERE event_id=$1`,
		} {
			if _, err := pg.pool.Exec(ctx, query, event.EventID); err == nil {
				t.Fatal("contribution guard accepted restoration or changed payment")
			}
		}
	} else if memory, ok := store.(*MemoryStore); ok {
		memory.mu.RLock()
		defer memory.mu.RUnlock()
		for _, id := range []string{event.EventID, late.EventID} {
			credit := memory.openAccessEvents[id].PublicCredit
			if credit.ProfileURL != "" || credit.PublicID != "" || credit.Name != event.PublicCredit.Name {
				t.Fatal("original memory event retained profile")
			}
		}
	}
}
