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
	"os"
	"strings"
	"testing"
	"time"
)

func sessionTestStore(t *testing.T) *PostgresStore {
	t.Helper()
	dsn := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL not set")
	}
	s, err := openTestPostgres(t, context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPersistentSessionsAcrossServersAndDeletion(t *testing.T) {
	store := sessionTestStore(t)
	ctx := context.Background()
	newServer := func() *Server {
		return NewServer(ServerConfig{BaseURL: "https://insider.example"}, store, log.New(io.Discard, "", 0))
	}
	first, second := newServer(), newServer()
	subscriber, err := store.GetOrCreateSubscriber(ctx, "reader@example.test", "reader")
	if err != nil {
		t.Fatal(err)
	}
	cookies := []*http.Cookie{}
	for _, u := range []*User{{Author: Author{PersonID: "reader"}, Email: "reader@example.test", AccessToken: "must-not-persist", Roles: []string{"insider-editor"}}, {SubscriberID: subscriber.ID, Subscriber: true}} {
		out := httptest.NewRecorder()
		if err := first.sessions.CreateContext(ctx, out, u); err != nil {
			t.Fatal(err)
		}
		cookie := out.Result().Cookies()[0]
		cookies = append(cookies, cookie)
		r := httptest.NewRequest("GET", "/account", nil)
		r.AddCookie(cookie)
		got, csrf := second.sessions.Current(r)
		if got == nil || csrf == "" || got.AccessToken != "" {
			t.Fatal("session did not survive new server")
		}
		if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
			t.Fatal("insecure session cookie")
		}
		var raw string
		if err := store.pool.QueryRow(ctx, `SELECT profile::text FROM insider_sessions WHERE token_hash=$1`, sessionHash(cookie.Value)).Scan(&raw); err != nil || strings.Contains(raw, "must-not-persist") || strings.Contains(raw, cookie.Value) {
			t.Fatal("session secret retained", err)
		}
	}
	r := httptest.NewRequest("POST", "/auth/logout", nil)
	r.AddCookie(cookies[0])
	if err := second.sessions.Logout(httptest.NewRecorder(), r); err != nil {
		t.Fatal(err)
	}
	if user, _ := first.sessions.Current(r); user != nil {
		t.Fatal("logout not shared")
	}
	if err := store.BeginAccountDeletion(ctx, "reader", "account-deleted:reader", time.Now()); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRequest("GET", "/", nil)
	r.AddCookie(cookies[1])
	if user, _ := second.sessions.Current(r); user != nil {
		t.Fatal("deleted subscriber session survived")
	}
	var n int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM insider_sessions`).Scan(&n); err != nil || n != 0 {
		t.Fatal("deleted profile retained", n, err)
	}
	if err := store.putSession(ctx, "stale", session{User: &User{Author: Author{PersonID: "reader"}}, CSRF: "x", ExpiresAt: time.Now().Add(time.Hour)}); err == nil {
		t.Fatal("stale insert resurrected profile")
	}
}

func TestPersistentOAuthAttemptConsumedAcrossServers(t *testing.T) {
	store := sessionTestStore(t)
	exchanges := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			exchanges++
			_ = r.ParseForm()
			if r.FormValue("code_verifier") == "" {
				t.Error("missing PKCE")
			}
			io.WriteString(w, `{"access_token":"access-token"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer access-token" {
			t.Error("missing profile token")
		}
		io.WriteString(w, `{"data":{"id":"reader","name":"Reader"}}`)
	}))
	defer provider.Close()
	config := OAuthConfig{BaseURL: provider.URL, ClientID: "client", RedirectURL: "https://insider.example/auth/callback"}
	first, second := NewSessionManager(true), NewSessionManager(true)
	first.persistence = store
	second.persistence = store
	out := httptest.NewRecorder()
	if err := first.StartOAuth(out, httptest.NewRequest("GET", "/auth/login?return_to=%2Faccount", nil), config); err != nil {
		t.Fatal(err)
	}
	location, _ := url.Parse(out.Header().Get("Location"))
	r := httptest.NewRequest("GET", "/auth/callback?code=code&state="+url.QueryEscape(location.Query().Get("state")), nil)
	r.AddCookie(out.Result().Cookies()[0])
	stale := httptest.NewRequest("GET", "/auth/callback?code=old-code&state=older-tab", nil)
	stale.AddCookie(out.Result().Cookies()[0])
	staleOut := httptest.NewRecorder()
	if _, _, err := second.CompleteOAuth(staleOut, stale, config, provider.Client()); !errors.Is(err, errOAuthAttemptUnavailable) || len(staleOut.Result().Cookies()) != 0 || exchanges != 0 {
		t.Fatal("older callback consumed or cleared a newer attempt", err)
	}
	user, to, err := second.CompleteOAuth(httptest.NewRecorder(), r, config, provider.Client())
	if err != nil || user.PersonID != "reader" || to != "/account" {
		t.Fatal("cross-process OAuth failed", err, to)
	}
	if _, _, err = first.CompleteOAuth(httptest.NewRecorder(), r, config, provider.Client()); err == nil || exchanges != 1 {
		t.Fatal("OAuth replay succeeded")
	}
	var raw []byte
	if err = store.pool.QueryRow(context.Background(), `SELECT profile FROM insider_sessions`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var saved User
	_ = json.Unmarshal(raw, &saved)
	if saved.AccessToken != "" {
		t.Fatal("unneeded OAuth token saved")
	}
}
