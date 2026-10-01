package insider

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestClosedArticleIgnoresSessionAccessButPreservesPublicArchive(t *testing.T) {
	for _, access := range []AccessLevel{AccessPublic, AccessMembers, AccessSubscribers} {
		t.Run(string(access), func(t *testing.T) {
			publication := testPublication()
			publication.Access = access
			publication.Markdown = strings.Repeat("preview-word ", 90) + "private-tail-marker"
			publication.HTML = string(RenderMarkdown(publication.Markdown))
			store := NewMemoryStore(publication)
			now := time.Now().UTC().Truncate(time.Second)
			if err := store.SaveServiceClosure(context.Background(), ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &now}, now); err != nil {
				t.Fatal(err)
			}
			server := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: "https://btcpp.dev"}, store, log.New(io.Discard, "", 0))
			cookies := httptest.NewRecorder()
			server.sessions.Create(cookies, &User{Membership: MemberActive, Subscriber: true})
			for _, suffix := range []string{"", "/source.md"} {
				r := httptest.NewRequest("GET", "/p/"+publication.Slug+suffix, nil)
				r.AddCookie(cookies.Result().Cookies()[0])
				w := httptest.NewRecorder()
				server.Routes().ServeHTTP(w, r)
				if w.Code != 200 || strings.Contains(w.Body.String(), "private-tail-marker") != (access == AccessPublic) {
					t.Fatal(suffix, w.Code, "incorrect article visibility")
				}
			}
		})
	}
}

func TestClosureEndsAccessWithoutRewritingLateSettlement(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				url := os.Getenv("INSIDER_TEST_DATABASE_URL")
				if url == "" {
					t.Skip("INSIDER_TEST_DATABASE_URL is not set")
				}
				pg, err := OpenPostgres(ctx, url)
				if err != nil {
					t.Fatal(err)
				}
				defer pg.Close()
				if err := pg.Migrate(ctx); err != nil {
					t.Fatal(err)
				}
				if _, err := pg.pool.Exec(ctx, `TRUNCATE insider_service_closure`); err != nil {
					t.Fatal(err)
				}
				defer pg.pool.Exec(ctx, `TRUNCATE insider_service_closure`)
				store = pg
			}
			now := time.Now().UTC().Truncate(time.Second)
			cutoff := now.Add(time.Minute)
			event := MembershipCommerceEvent{EventID: randomUUID(), Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct, SourceReference: randomUUID(), PersonID: randomUUID(), AmountCents: MonthlyMembershipCents, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0)}
			if err := store.SaveServiceClosure(ctx, ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &cutoff}, now); err != nil {
				t.Fatal(err)
			}
			// A provider event may arrive after closure; its original purchased term survives.
			if err := store.ApplyMembershipEvent(ctx, event); err != nil {
				t.Fatal(err)
			}
			for _, at := range []time.Time{cutoff.Add(-time.Second), cutoff, cutoff.Add(time.Hour)} {
				for _, article := range []bool{false, true} {
					var allowed bool
					var err error
					if article {
						allowed, err = store.HasPaidAccess(ctx, event.PersonID, randomUUID(), at)
					} else {
						allowed, err = store.HasMembershipAccess(ctx, event.PersonID, at)
					}
					if err != nil || allowed != at.Before(cutoff) {
						t.Fatal(at, article, allowed, err)
					}
				}
			}
			grants, err := store.ListAccessGrants(ctx, 1000)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, grant := range grants {
				if grant.PersonID == event.PersonID {
					found = true
					if grant.EndsAt == nil || !grant.EndsAt.Equal(event.AccessEndsAt) || grant.RevokedAt != nil {
						t.Fatal("purchased term changed", grant)
					}
				}
			}
			if !found {
				t.Fatal("settlement grant missing")
			}
		})
	}
}

func TestClosedInsiderRejectsAllPurchaseEntrypoints(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveServiceClosure(context.Background(), ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &now}, now); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev", DemoMode: true}, store, log.New(io.Discard, "", 0))
	for _, path := range []string{"/account/membership/checkout", "/p/article/purchase", "/p/article/open-access/checkout", "/api/articles/article/tips"} {
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if w.Code != http.StatusGone {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
}
