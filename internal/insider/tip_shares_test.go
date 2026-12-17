package insider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func tipSharePublication() *Publication {
	p := testPublication()
	p.Authors = []Author{{PersonID: "author-a", Name: "Ada"}, {PersonID: "author-b", Name: "Bob"}}
	return p
}
func tipShareAdmin() *User {
	return &User{Author: Author{PersonID: "admin", Name: "Admin"}, Roles: []string{"global-admin"}}
}
func TestTipShareAllocationGrossPoolAndRounding(t *testing.T) {
	p := tipSharePublication()
	policy := defaultTipSharePolicy()
	for _, tc := range []struct{ gross, pool, a, b int64 }{{1000, 200, 100, 100}, {21, 4, 2, 2}, {25, 5, 3, 2}, {1000000, 200000, 100000, 100000}} {
		a, err := policy.Allocate(p, tc.gross)
		if err != nil {
			t.Fatal(err)
		}
		if a.PoolSats != tc.pool || a.Authors[0].AmountSats != tc.a || a.Authors[1].AmountSats != tc.b {
			t.Fatal(a)
		}
		p.Authors[0], p.Authors[1] = p.Authors[1], p.Authors[0]
		reordered, _ := policy.Allocate(p, tc.gross)
		if !reflect.DeepEqual(a, reordered) {
			t.Fatal("byline ordering changed rounding")
		}
	}
	pool := 3000
	policy.Pieces[p.ID] = TipPieceShare{PoolBPS: &pool, Weights: map[string]int{"author-a": 7500, "author-b": 2500}}
	a, err := policy.Allocate(p, 1000)
	if err != nil || a.PoolSats != 300 || a.Authors[0].AmountSats != 225 || a.Authors[1].AmountSats != 75 {
		t.Fatal(a, err)
	}
	p.Authors = append(p.Authors, Author{PersonID: "author-c", Name: "Cara"})
	if _, err = policy.Allocate(p, 1000); err == nil {
		t.Fatal("byline drift did not require a split review")
	}
}
func TestTipSharePolicyMemory(t *testing.T)   { testTipSharePolicyStore(t, NewMemoryStore()) }
func TestTipSharePolicyPostgres(t *testing.T) { testTipSharePolicyStore(t, sessionTestStore(t)) }
func testTipSharePolicyStore(t *testing.T, store Store) {
	ctx := context.Background()
	p := tipSharePublication()
	p.ID = ""
	if err := store.Save(ctx, p); err != nil {
		t.Fatal(err)
	}
	original, _ := store.GetByID(ctx, p.ID)
	admin := tipShareAdmin()
	editor := &User{Author: Author{PersonID: "editor"}, Roles: []string{"insider-editor"}}
	author := &User{Author: p.Authors[0], Roles: []string{"insider-reporter"}}
	percent := 3000
	if err := store.UpdateTipSharePolicy(ctx, editor, 0, "", &percent, nil); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("editor changed global policy", err)
	}
	if err := store.UpdateTipSharePolicy(ctx, author, 0, p.ID, &percent, nil); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("author changed own rates", err)
	}
	before, _ := store.TipSharePolicy(ctx)
	frozen, _ := before.Allocate(p, 1000)
	if err := store.UpdateTipSharePolicy(ctx, admin, 0, "", &percent, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateTipSharePolicy(ctx, admin, 0, "", &percent, nil); !errors.Is(err, ErrEditorialConflict) {
		t.Fatal("stale settings overwritten", err)
	}
	override := 4000
	if err := store.UpdateTipSharePolicy(ctx, editor, 1, p.ID, &override, map[string]int{"author-a": 7000, "author-b": 3000}); err != nil {
		t.Fatal(err)
	}
	current, _ := store.TipSharePolicy(ctx)
	got, _ := current.Allocate(p, 1000)
	if current.Version != 2 || current.UpdatedBy != editor.PersonID || got.PoolSats != 400 || got.Authors[0].AmountSats != 280 || frozen.PoolSats != 200 {
		t.Fatal("wrong policy or rewritten prior allocation", current, got, frozen)
	}
	unchanged, _ := store.GetByID(ctx, p.ID)
	if !reflect.DeepEqual(original, unchanged) {
		t.Fatal("tip policy changed article content or scheduling")
	}
	current.Pieces[p.ID].Weights["author-a"] = 1
	again, _ := store.TipSharePolicy(ctx)
	if again.Pieces[p.ID].Weights["author-a"] != 7000 {
		t.Fatal("mutable policy escaped store")
	}
	if err := store.UpdateTipSharePolicy(ctx, editor, 2, p.ID, nil, nil); err != nil {
		t.Fatal(err)
	}
	current, _ = store.TipSharePolicy(ctx)
	got, _ = current.Allocate(p, 1000)
	if got.PoolSats != 300 || got.Authors[0].AmountSats != 150 {
		t.Fatal("reset did not inherit current default", got)
	}
	// Concurrent saves using one displayed version cannot overwrite each other.
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); results <- store.UpdateTipSharePolicy(ctx, admin, 3, "", &percent, nil) }()
	}
	wg.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrEditorialConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
}

func TestTipShareHTTPAdminEditorAndAuthorPermissions(t *testing.T) {
	p := tipSharePublication()
	store := NewMemoryStore(p)
	server := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: "https://btcpp.dev"}, store, log.New(io.Discard, "", 0))
	for _, tc := range []struct {
		role          string
		global, piece int
	}{{"global-admin", 200, 200}, {"insider-editor", 403, 200}, {"insider-reporter", 403, 403}, {"insider-contributor", 403, 403}} {
		u := &User{Author: p.Authors[0], Roles: []string{tc.role}}
		rec := httptest.NewRecorder()
		server.sessions.Create(rec, u)
		cookie := rec.Result().Cookies()[0]
		for _, route := range []struct {
			path string
			want int
		}{{"/studio/settings/tips", tc.global}, {"/studio/articles/" + p.ID + "/tip-shares", tc.piece}} {
			req := httptest.NewRequest("GET", route.path, nil)
			req.AddCookie(cookie)
			out := httptest.NewRecorder()
			server.Routes().ServeHTTP(out, req)
			if out.Code != route.want {
				t.Fatal(tc.role, route.path, out.Code, out.Body.String())
			}
			_, csrf := server.sessions.Current(req)
			form := url.Values{"csrf": {csrf}, "version": {"0"}, "pool_percent": {"20"}, "authors_key": {tipShareAuthorsKey(p.Authors)}}
			post := httptest.NewRequest("POST", route.path, strings.NewReader(form.Encode()))
			post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			post.AddCookie(cookie)
			out = httptest.NewRecorder()
			server.Routes().ServeHTTP(out, post)
			if route.want == 403 && out.Code != 403 {
				t.Fatal("direct POST bypassed role check", tc.role, out.Code)
			}
			if route.want == 200 && out.Code != 303 && out.Code != 409 {
				t.Fatal(out.Code, out.Body.String())
			}
		}
	}
	admin := httptest.NewRecorder()
	server.sessions.Create(admin, tipShareAdmin())
	r := httptest.NewRequest("POST", "/studio/settings/tips", strings.NewReader("version=0&pool_percent=100"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(admin.Result().Cookies()[0])
	out := httptest.NewRecorder()
	server.Routes().ServeHTTP(out, r)
	if out.Code != 400 {
		t.Fatal("missing CSRF accepted")
	}
}

func TestTipShareCustomRemainderAndValidation(t *testing.T) {
	authors := tipSharePublication().Authors
	for _, tc := range []struct {
		a, b         string
		wantA, wantB int
		invalid      bool
	}{{"", "", 0, 0, false}, {"60", "", 6000, 4000, false}, {"0", "", 0, 10000, false}, {"60", "40", 6000, 4000, false}, {"60", "60", 0, 0, true}, {"-1", "", 0, 0, true}, {"1e2", "", 0, 0, true}, {"20.001", "", 0, 0, true}} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(url.Values{"author_author-a": {tc.a}, "author_author-b": {tc.b}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.ParseForm()
		weights, err := parseTipAuthorWeights(r, authors)
		if (err != nil) != tc.invalid {
			t.Fatal(tc, err)
		}
		if err == nil && (weights["author-a"] != tc.wantA || weights["author-b"] != tc.wantB) {
			t.Fatal(tc, weights)
		}
	}
}

func TestTipEarningsAreBoundToSignedInAuthor(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/internal/insider/tip-earnings/author-a" || r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("earnings identity/auth changed", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{"accrued_sats": 100, "balance_sats": 100, "entries": []any{}})
	}))
	defer backend.Close()
	s := NewServer(ServerConfig{BaseURL: "http://example.test", TipEndpoint: backend.URL + "/api/internal/insider/tips", TipToken: "test-token"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	out := httptest.NewRecorder()
	s.sessions.Create(out, &User{Author: Author{PersonID: "author-a"}, Roles: []string{"insider-reporter"}})
	r := httptest.NewRequest("GET", "/studio/earnings?person_id=author-b", nil)
	r.AddCookie(out.Result().Cookies()[0])
	out = httptest.NewRecorder()
	s.Routes().ServeHTTP(out, r)
	if out.Code != 200 || !strings.Contains(out.Body.String(), "100 sats in tip earnings") {
		t.Fatal(out.Code, out.Body.String())
	}
}

func TestTipShareFormRejectsChangedByline(t *testing.T) {
	p := tipSharePublication()
	store := NewMemoryStore(p)
	server := NewServer(ServerConfig{BaseURL: "http://example.test"}, store, log.New(io.Discard, "", 0))
	out := httptest.NewRecorder()
	server.sessions.Create(out, tipShareAdmin())
	cookie := out.Result().Cookies()[0]
	r := httptest.NewRequest("GET", "/studio/articles/"+p.ID+"/tip-shares", nil)
	r.AddCookie(cookie)
	_, csrf := server.sessions.Current(r)
	key := tipShareAuthorsKey(p.Authors)
	p.Authors = append(p.Authors, Author{PersonID: "author-c", Name: "Cara"})
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrf": {csrf}, "version": {"0"}, "authors_key": {key}, "pool_percent": {"30"}, "author_author-a": {"50"}, "author_author-b": {"50"}}
	r = httptest.NewRequest("POST", "/studio/articles/"+p.ID+"/tip-shares", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(cookie)
	out = httptest.NewRecorder()
	server.Routes().ServeHTTP(out, r)
	policy, _ := store.TipSharePolicy(context.Background())
	if out.Code != 409 || policy.Version != 0 {
		t.Fatal("stale byline silently changed financial policy", out.Code, policy.Version)
	}
}
