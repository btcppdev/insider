package insider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func xTestConfig() XConfig {
	return XConfig{ClientID: "client-fixture", ClientSecret: "secret-fixture", Username: "btcinsider__", TokenKey: strings.Repeat("k", 32)}
}
func TestXConfig(t *testing.T) {
	c := xTestConfig()
	if !c.Enabled() || c.Validate() != nil {
		t.Fatal("complete config rejected")
	}
	for _, c := range []XConfig{{}, {Username: "btcinsider__"}} {
		if c.Enabled() || c.Validate() != nil {
			t.Fatal("disabled config rejected")
		}
	}
	for _, field := range []string{"client", "secret", "key", "username"} {
		c := xTestConfig()
		switch field {
		case "client":
			c.ClientID = ""
		case "secret":
			c.ClientSecret = ""
		case "key":
			c.TokenKey = "short"
		case "username":
			c.Username = "@btcinsider__"
		}
		if c.Enabled() || c.Validate() == nil {
			t.Fatal("invalid config accepted", field)
		}
	}
}

func testXOAuth(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	cfg := xTestConfig()
	username, scope, refresh := "other_account", xOAuthScopes, "refresh-fixture"
	exchanges := 0
	var expectedChallenge string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			id, secret, ok := r.BasicAuth()
			if !ok || id != cfg.ClientID || secret != cfg.ClientSecret {
				t.Error("missing confidential client authentication")
			}
			r.ParseForm()
			digest := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(digest[:]) != expectedChallenge || r.Form.Get("redirect_uri") != "http://insider.example/auth/x/callback" {
				t.Error("wrong PKCE or callback")
			}
			exchanges++
			json.NewEncoder(w).Encode(xOAuthToken{AccessToken: "access-fixture", RefreshToken: refresh, TokenType: "bearer", ExpiresIn: 7200, Scope: scope})
		case "/2/users/me":
			if r.Header.Get("Authorization") != "Bearer access-fixture" {
				t.Error("wrong access token")
			}
			fmt.Fprintf(w, `{"data":{"id":"12345","username":%q,"name":"Insider"}}`, username)
		default:
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer provider.Close()
	server := NewServer(ServerConfig{BaseURL: "http://insider.example", DemoMode: true, X: cfg, XUserAccessToken: "legacy-must-not-be-used"}, store, log.New(io.Discard, "", 0))
	x := server.xAuthorization
	x.apiBase, x.tokenEndpoint, x.authEndpoint = provider.URL, provider.URL+"/token", provider.URL+"/authorize"
	for _, role := range []string{"insider-reporter", "insider-contributor"} {
		for _, path := range []string{"/studio/x/connect", "/studio/x/check", "/studio/x/publishing", "/studio/x/disconnect"} {
			if w := editorialRequest(t, server, editorialUser("person", role), "POST", path, nil); w.Code != 403 {
				t.Fatal("non-editor can manage X", path, w.Code)
			}
		}
	}
	user := editorialUser("editor", "insider-editor")
	login := httptest.NewRecorder()
	server.sessions.Create(login, user)
	probe := httptest.NewRequest("GET", "/", nil)
	for _, c := range login.Result().Cookies() {
		probe.AddCookie(c)
	}
	_, csrf := server.sessions.Current(probe)
	connect := func() (*http.Cookie, url.Values) {
		r := httptest.NewRequest("POST", "/studio/x/connect", strings.NewReader(url.Values{"csrf": {csrf}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		for _, c := range login.Result().Cookies() {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, r)
		location, err := url.Parse(w.Header().Get("Location"))
		if err != nil || w.Code != 303 || location.Query().Get("scope") != xOAuthScopes || location.Query().Get("code_challenge_method") != "S256" {
			t.Fatal("bad authorization redirect", w.Code)
		}
		expectedChallenge = location.Query().Get("code_challenge")
		if strings.Contains(location.String(), cfg.ClientSecret) {
			t.Fatal("client secret in URL")
		}
		return w.Result().Cookies()[0], location.Query()
	}
	callback := func(cookie *http.Cookie, query url.Values, anotherEditor bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/auth/x/callback?"+url.Values{"state": {query.Get("state")}, "code": {"fixture"}}.Encode(), nil)
		cookies := login.Result().Cookies()
		if anotherEditor {
			out := httptest.NewRecorder()
			server.sessions.Create(out, editorialUser("other", "insider-editor"))
			cookies = out.Result().Cookies()
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, r)
		return w
	}
	badCSRF := httptest.NewRequest("POST", "/studio/x/connect", nil)
	for _, c := range login.Result().Cookies() {
		badCSRF.AddCookie(c)
	}
	w := httptest.NewRecorder()
	server.Routes().ServeHTTP(w, badCSRF)
	if w.Code != 400 {
		t.Fatal("missing CSRF accepted")
	}
	cookie, query := connect()
	callback(cookie, query, false)
	if _, err := x.Store.XConnection(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatal("wrong account saved")
	}
	username = cfg.Username
	cookie, query = connect()
	query.Set("state", "wrong")
	before := exchanges
	if w := callback(cookie, query, false); w.Code != 400 || exchanges != before {
		t.Fatal("bad state accepted")
	}
	cookie, query = connect()
	if w := callback(cookie, query, true); w.Code != 400 || exchanges != before {
		t.Fatal("different editor accepted")
	}
	for _, missing := range []string{"scope", "media", "refresh"} {
		scope, refresh = xOAuthScopes, "refresh-fixture"
		if missing == "scope" {
			scope = "tweet.read users.read"
		} else if missing == "media" {
			scope = xOAuthPublishingScopes
		} else {
			refresh = ""
		}
		cookie, query = connect()
		callback(cookie, query, false)
		if _, err := x.Store.XConnection(ctx); !errors.Is(err, ErrNotFound) {
			t.Fatal("incomplete grant saved", missing)
		}
	}
	scope, refresh = xOAuthScopes, "refresh-fixture"
	cookie, query = connect()
	if w := callback(cookie, query, false); w.Code != 303 {
		t.Fatal("callback failed", w.Code)
	}
	c, err := x.Store.XConnection(ctx)
	if err != nil || c.PublishingEnabled || c.UserID != "12345" {
		t.Fatal("connection not saved paused", err)
	}
	if bytes.Contains(c.TokenCipher, []byte("fixture")) {
		t.Fatal("token stored as plaintext")
	}
	if _, err = x.access(ctx, true); !errors.Is(err, ErrDestinationNotConfigured) {
		t.Fatal("connecting enabled publication")
	}
	if _, err = server.publisher.X.TokenSource(ctx); !errors.Is(err, ErrDestinationNotConfigured) {
		t.Fatal("legacy token bypassed pause")
	}
	if w := callback(cookie, query, false); w.Code != 400 {
		t.Fatal("callback replay accepted")
	}
	if w := editorialRequest(t, server, user, "GET", "/studio/x", nil); w.Code != 200 || !strings.Contains(w.Body.String(), "Enable X publishing") || strings.Contains(w.Body.String(), "access-fixture") {
		t.Fatal("settings page failed", w.Code)
	}
	if w := editorialRequest(t, server, user, "POST", "/studio/x/check", nil); !strings.Contains(w.Header().Get("Location"), "verified") {
		t.Fatal("connection check failed", w.Header().Get("Location"))
	}
	editorialRequest(t, server, user, "POST", "/studio/x/publishing", url.Values{"enabled": {"true"}})
	if token, err := x.access(ctx, true); err != nil || token != "access-fixture" {
		t.Fatal("could not enable", err)
	}
	editorialRequest(t, server, user, "POST", "/studio/x/publishing", url.Values{"enabled": {"false"}})
	if _, err := x.access(ctx, true); !errors.Is(err, ErrDestinationNotConfigured) {
		t.Fatal("pause did not stop publishing")
	}
	editorialRequest(t, server, user, "POST", "/studio/x/disconnect", nil)
	if _, err := x.access(ctx, false); !errors.Is(err, ErrDestinationNotConfigured) {
		t.Fatal("disconnect retained tokens")
	}
}
func TestXOAuthMemory(t *testing.T)   { testXOAuth(t, NewMemoryStore()) }
func TestXOAuthPostgres(t *testing.T) { testXOAuth(t, sessionTestStore(t)) }

func testXRefresh(t *testing.T, store XConnectionStore) {
	t.Helper()
	ctx := context.Background()
	cfg := xTestConfig()
	var mu sync.Mutex
	refreshes := 0
	reject := false
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		refreshes++
		id, secret, ok := r.BasicAuth()
		r.ParseForm()
		if !ok || id != cfg.ClientID || secret != cfg.ClientSecret || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-old" {
			t.Error("wrong refresh authorization")
		}
		if reject {
			w.WriteHeader(400)
			io.WriteString(w, `{"error":"invalid_grant","secret":"do-not-expose"}`)
			return
		}
		json.NewEncoder(w).Encode(xOAuthToken{AccessToken: "access-new", RefreshToken: "refresh-rotated", TokenType: "bearer", ExpiresIn: 7200, Scope: xOAuthScopes})
	}))
	defer provider.Close()
	newAuth := func() *XAuthorization { return &XAuthorization{Config: cfg, Store: store, tokenEndpoint: provider.URL} }
	x := newAuth()
	seed := func() *XConnection {
		cipher, err := x.encryptToken("12345", xOAuthToken{AccessToken: "access-old", RefreshToken: "refresh-old", Scope: xOAuthScopes})
		if err != nil {
			t.Fatal(err)
		}
		c := &XConnection{UserID: "12345", Username: cfg.Username, TokenCipher: cipher, ExpiresAt: time.Now().Add(-time.Hour), ConnectedAt: time.Now(), PublishingEnabled: true}
		if err = store.SaveXConnection(ctx, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	seed()
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			token, err := newAuth().access(ctx, true)
			if err != nil || token != "access-new" {
				t.Errorf("concurrent refresh failed: %v", err)
			}
		}()
	}
	workers.Wait()
	if refreshes != 1 {
		t.Fatal("refresh token spent multiple times", refreshes)
	}
	c, err := store.XConnection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := newAuth().decryptToken(c)
	if err != nil || decoded.RefreshToken != "refresh-rotated" {
		t.Fatal("rotation was not durable", err)
	}
	if token, err := newAuth().access(ctx, true); err != nil || token != "access-new" || refreshes != 1 {
		t.Fatal("restart lost rotated access", err)
	}
	changed := cloneXConnection(c)
	changed.UserID = "67890"
	if _, err := x.decryptToken(changed); err == nil {
		t.Fatal("cipher not bound to X user")
	}
	otherClient := newAuth()
	otherClient.Config.ClientID = "other-client"
	if _, err := otherClient.decryptToken(c); err == nil {
		t.Fatal("cipher not bound to app")
	}
	seed()
	reject = true
	for i := 0; i < 2; i++ {
		if _, err := x.access(ctx, true); err == nil || strings.Contains(err.Error(), "do-not-expose") {
			t.Fatal("failed refresh accepted or leaked provider response", err)
		}
	}
	if refreshes != 2 {
		t.Fatal("invalid refresh retried")
	}
	c, err = store.XConnection(ctx)
	if err != nil || !c.ReconnectRequired {
		t.Fatal("reconnect requirement not persisted")
	}
}
func TestXRefreshMemory(t *testing.T)   { testXRefresh(t, NewMemoryStore()) }
func TestXRefreshPostgres(t *testing.T) { testXRefresh(t, sessionTestStore(t)) }
