package insider

import (
	"context"
	"encoding/json"
	"github.com/btcppdev/insider/internal/emaildirectory"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPostgresDirectoryVerifiedSignupAndOptOut(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL required")
	}
	ctx := context.Background()

	admin, err := pgxpool.New(ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	schema := "directory_" + strings.ReplaceAll(randomUUID(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(database)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	store := &PostgresStore{pool: pool}
	t.Cleanup(func() {
		pool.Close()
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	email := "directory-" + randomUUID() + "@example.test"
	sub, err := store.GetOrCreateSubscriber(ctx, email, "")
	if err != nil {
		t.Fatal(err)
	}
	c := emaildirectory.Contact{ID: randomUUID(), Email: email, Memberships: []emaildirectory.Membership{}}
	person := randomUUID()
	ensured := false
	down := false
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(503)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/verified-account") {
			ensured = true
			json.NewEncoder(w).Encode(emaildirectory.Account{PersonID: person, ContactID: c.ID, Email: email})
			return
		}
		if r.Method == "PUT" {
			var body struct {
				Changes []emaildirectory.Change `json:"changes"`
				Import  bool                    `json:"import_only"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			for _, change := range body.Changes {
				m := c.Membership(change.Newsletter)
				if !body.Import && m.Version != change.ExpectedVersion {
					w.WriteHeader(409)
					return
				}
			}
			for _, change := range body.Changes {
				m := c.Membership(change.Newsletter)
				if body.Import && m.Version > 0 {
					continue
				}
				status := "unsubscribed"
				if change.Subscribed {
					status = "subscribed"
				}
				c.Memberships = []emaildirectory.Membership{{Service: "insider", Newsletter: change.Newsletter, Status: status, Version: m.Version + 1, DeliveryMode: change.DeliveryMode}}
			}
		}
		json.NewEncoder(w).Encode(c)
	}))
	defer remote.Close()
	server := NewServer(ServerConfig{BitcoinPlusPlus: remote.URL, EmailDirectoryToken: strings.Repeat("d", 32)}, store, log.New(io.Discard, "", 0))
	_, token, err := NewSubscriberToken(sub.ID, SubscriberTokenConfirmation, "insider.deep-dives", "signup", time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSubscriberToken(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConfirmSubscription(ctx, token.TokenHash, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = server.syncDirectorySubscriber(ctx, store, sub.ID); err != nil {
		t.Fatal(err)
	}
	sub, err = store.SubscriberByID(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !ensured || sub.PersonID != person || sub.SharedContactID != c.ID {
		t.Fatalf("verified signup not linked: %+v", sub)
	}
	if allowed, err := server.directoryAllowed(ctx, email, []string{"insider.deep-dives"}); err != nil || !allowed {
		t.Fatalf("initial delivery %v %v", allowed, err)
	}
	down = true
	prefs := append([]SubscriptionPreference(nil), sub.Preferences...)
	for i := range prefs {
		if prefs[i].Stream == "insider.deep-dives" {
			prefs[i].Status = SubscriptionUnsubscribed
		}
	}
	if err = store.SaveSubscriberPreferences(ctx, sub.ID, prefs, nil, "test-optout", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = server.syncDirectorySubscriber(ctx, store, sub.ID); err == nil {
		t.Fatal("outage ignored")
	}
	var pending int
	if err = store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_directory_changes WHERE subscriber_id=$1`, sub.ID).Scan(&pending); err != nil || pending != 1 {
		t.Fatal("unsubscribe lost")
	}
	down = false
	if err = server.syncDirectorySubscriber(ctx, store, sub.ID); err != nil {
		t.Fatal(err)
	}
	if c.Membership("insider.deep-dives").Status != "unsubscribed" {
		t.Fatal("unsubscribe not propagated")
	}
	c.Memberships[0].Status = "subscribed"
	c.Memberships[0].Version++
	if err = server.syncDirectorySubscriber(ctx, store, sub.ID); err != nil {
		t.Fatal(err)
	}
	updated, err := store.SubscriberByID(ctx, sub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Active(time.Now()) {
		t.Fatal("central resubscription not projected")
	}
	if err = store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_directory_changes WHERE subscriber_id=$1`, sub.ID).Scan(&pending); err != nil || pending != 0 {
		t.Fatal("projection loop")
	}
}
