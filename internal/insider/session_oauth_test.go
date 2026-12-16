package insider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type rememberedLoginFixture struct {
	manager       *SessionManager
	config        OAuthConfig
	provider      *httptest.Server
	cookie        *http.Cookie
	clock         atomic.Int64
	refreshes     atomic.Int32
	profiles      atomic.Int32
	profileStatus atomic.Int32
	refreshStatus atomic.Int32
	role          atomic.Bool
	wrongPerson   atomic.Bool
}

func rememberedLogin(t *testing.T, persistence sessionPersistence) *rememberedLoginFixture {
	t.Helper()
	f := &rememberedLoginFixture{}
	f.clock.Store(time.Now().Unix())
	f.role.Store(true)
	f.provider = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			_ = r.ParseForm()
			if r.Form.Get("grant_type") == "refresh_token" {
				if status := f.refreshStatus.Load(); status != 0 {
					w.WriteHeader(int(status))
					return
				}
				if r.Form.Get("refresh_token") != fmt.Sprintf("refresh-%d", f.refreshes.Load()) {
					t.Error("single-use refresh token replayed")
					w.WriteHeader(400)
					return
				}
				f.refreshes.Add(1)
			}
			n := f.refreshes.Load()
			json.NewEncoder(w).Encode(map[string]any{"access_token": fmt.Sprintf("access-%d", n), "refresh_token": fmt.Sprintf("refresh-%d", n), "expires_in": 3600, "token_type": "Bearer", "scope": "identity:self:read profile:self:read offline_access"})
		case "/api/v1/me":
			f.profiles.Add(1)
			if status := f.profileStatus.Load(); status != 0 {
				w.WriteHeader(int(status))
				return
			}
			if r.Header.Get("Authorization") != fmt.Sprintf("Bearer access-%d", f.refreshes.Load()) {
				t.Error("stale access token")
				w.WriteHeader(401)
				return
			}
			roles := []string{}
			if f.role.Load() {
				roles = append(roles, "insider-editor")
			}
			person := "reader"
			if f.wrongPerson.Load() {
				person = "someone-else"
			}
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"id": person, "name": "Reader", "roles": roles}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.provider.Close)
	f.config = OAuthConfig{BaseURL: f.provider.URL, ClientID: "client", ClientSecret: "secret", RedirectURL: "https://insider.example/auth/callback", TokenKey: strings.Repeat("key!", 8)}
	f.manager = f.replica(persistence)
	start := httptest.NewRecorder()
	if err := f.manager.StartOAuth(start, httptest.NewRequest("GET", "/auth/login?return_to=%2Fstudio", nil), f.config); err != nil {
		t.Fatal(err)
	}
	redirect, _ := url.Parse(start.Header().Get("Location"))
	if !strings.Contains(redirect.Query().Get("scope"), "offline_access") {
		t.Fatal("missing renewal consent")
	}
	req := httptest.NewRequest("GET", "/auth/callback?code=one-time&state="+url.QueryEscape(redirect.Query().Get("state")), nil)
	req.AddCookie(start.Result().Cookies()[0])
	complete := httptest.NewRecorder()
	_, to, err := f.manager.CompleteOAuth(complete, req, f.config, f.provider.Client())
	if err != nil || to != "/studio" {
		t.Fatal("login", to, err)
	}
	for _, cookie := range complete.Result().Cookies() {
		if cookie.Name == "insider_session" {
			f.cookie = cookie
		}
	}
	if f.cookie == nil || f.cookie.MaxAge != 30*24*3600 || !f.cookie.HttpOnly || !f.cookie.Secure || f.cookie.SameSite != http.SameSiteLaxMode {
		t.Fatal("invalid remembered cookie")
	}
	return f
}

func (f *rememberedLoginFixture) replica(p sessionPersistence) *SessionManager {
	m := NewSessionManager(true)
	m.persistence, m.oauth, m.httpClient = p, f.config, f.provider.Client()
	m.now = func() time.Time { return time.Unix(f.clock.Load(), 0) }
	return m
}

func (f *rememberedLoginFixture) request() *http.Request {
	r := httptest.NewRequest("GET", "/studio", nil)
	r.AddCookie(f.cookie)
	return r
}

func TestRememberedSessionRenewalAndPermissionChanges(t *testing.T) {
	f := rememberedLogin(t, nil)
	user, csrf := f.manager.Current(f.request())
	if user == nil || !user.CanEdit() {
		t.Fatal("missing initial role")
	}
	f.role.Store(false)
	f.clock.Add(int64((16 * time.Minute) / time.Second))
	user, nextCSRF := f.manager.Current(f.request())
	if user == nil || user.CanEdit() || nextCSRF != csrf || f.refreshes.Load() != 0 {
		t.Fatal("role change was not rechecked")
	}
	f.clock.Add(int64((2 * time.Hour) / time.Second))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, c := f.manager.Current(f.request())
			if u == nil || c != csrf {
				t.Error("session lost during refresh")
			}
		}()
	}
	wg.Wait()
	if f.refreshes.Load() != 1 {
		t.Fatal("concurrent requests rotated more than once", f.refreshes.Load())
	}
	f.profileStatus.Store(401)
	f.clock.Add(int64((16 * time.Minute) / time.Second))
	if user, _ := f.manager.Current(f.request()); user != nil {
		t.Fatal("revoked authorization retained")
	}
	f.profileStatus.Store(0)
	if user, _ := f.manager.Current(f.request()); user != nil {
		t.Fatal("revoked session resurrected")
	}
}

func TestRememberedSessionOutagePreservesRotatedToken(t *testing.T) {
	f := rememberedLogin(t, nil)
	f.clock.Add(2 * 3600)
	f.refreshStatus.Store(503)
	if u, _ := f.manager.Current(f.request()); u != nil {
		t.Fatal("stale permissions allowed during token outage")
	}
	f.refreshStatus.Store(0)
	f.profileStatus.Store(503)
	if u, _ := f.manager.Current(f.request()); u != nil {
		t.Fatal("stale permissions allowed during profile outage")
	}
	if f.refreshes.Load() != 1 {
		t.Fatal("did not rotate")
	}
	f.profileStatus.Store(0)
	if u, _ := f.manager.Current(f.request()); u == nil || f.refreshes.Load() != 1 {
		t.Fatal("lost rotated credentials during profile outage")
	}
	f.clock.Add(30 * 24 * 3600)
	if u, _ := f.manager.Current(f.request()); u != nil {
		t.Fatal("session exceeded absolute lifetime")
	}
}

func TestRememberedSessionRejectsIdentityAndCredentialChanges(t *testing.T) {
	for _, reason := range []string{"person", "key", "refresh"} {
		t.Run(reason, func(t *testing.T) {
			f := rememberedLogin(t, nil)
			f.clock.Add(2 * 3600)
			switch reason {
			case "person":
				f.wrongPerson.Store(true)
			case "key":
				f.manager.oauth.TokenKey = strings.Repeat("other-key", 8)
			case "refresh":
				f.refreshStatus.Store(400)
			}
			if u, _ := f.manager.Current(f.request()); u != nil {
				t.Fatal("retained invalid session")
			}
		})
	}
}

func TestRememberedSessionEncryptionBoundToAccountClientAndCookie(t *testing.T) {
	f := rememberedLogin(t, nil)
	item := f.manager.sessions[f.cookie.Value]
	if strings.Contains(string(item.TokenCipher), "refresh-0") || item.User.AccessToken != "" || item.User.RefreshToken != "" {
		t.Fatal("plaintext token persisted")
	}
	for _, binding := range []string{"cookie", "person", "client"} {
		id, person, config := f.cookie.Value, "reader", f.config
		switch binding {
		case "cookie":
			id = "other"
		case "person":
			person = "other"
		case "client":
			config.ClientID = "other"
		}
		if _, err := decryptSessionToken(config, id, person, item.TokenCipher); err == nil {
			t.Fatal("accepted swapped credentials", binding)
		}
	}
	short := httptest.NewRecorder()
	if err := f.manager.CreateContext(context.Background(), short, &User{Subscriber: true, SubscriberID: "subscriber"}); err != nil {
		t.Fatal(err)
	}
	if short.Result().Cookies()[0].MaxAge != 3600 {
		t.Fatal("extended passwordless subscriber session")
	}
}

func TestPersistentRememberedSessionRefreshAcrossReplicas(t *testing.T) {
	store := sessionTestStore(t)
	f := rememberedLogin(t, store)
	other := f.replica(store)
	var raw string
	var encrypted []byte
	if err := store.pool.QueryRow(context.Background(), `SELECT profile::text,oauth_token_cipher FROM insider_sessions WHERE token_hash=$1`, sessionHash(f.cookie.Value)).Scan(&raw, &encrypted); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "access-0") || strings.Contains(raw, "refresh-0") || strings.Contains(string(encrypted), "refresh-0") {
		t.Fatal("database retained plaintext credentials")
	}
	f.clock.Add(2 * 3600)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := f.manager
			if i%2 == 0 {
				m = other
			}
			if u, _ := m.Current(f.request()); u == nil {
				t.Error("replica lost remembered session")
			}
		}(i)
	}
	wg.Wait()
	if f.refreshes.Load() != 1 {
		t.Fatal("replicas replayed refresh token", f.refreshes.Load())
	}
	if err := other.Logout(httptest.NewRecorder(), f.request()); err != nil {
		t.Fatal(err)
	}
	if u, _ := f.manager.Current(f.request()); u != nil {
		t.Fatal("logout did not revoke shared session")
	}
}
