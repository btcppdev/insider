package insider

import (
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOAuthCallbackRecovery(t *testing.T) {
	server := NewServer(ServerConfig{BaseURL: "https://insider.example"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	routes := server.Routes()
	request := httptest.NewRequest("GET", "/auth/callback?code=private-one-time-code&state=private-state", nil)
	out := httptest.NewRecorder()
	routes.ServeHTTP(out, request)
	if out.Code != http.StatusSeeOther || out.Header().Get("Location") != "/auth/restart" || out.Header().Get("Cache-Control") != "no-store" || out.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing clean callback recovery", out.Code, out.Header())
	}
	if strings.Contains(out.Body.String(), "private-one-time-code") || strings.Contains(out.Body.String(), "private-state") {
		t.Fatal("echoed callback credentials")
	}
	out = httptest.NewRecorder()
	routes.ServeHTTP(out, httptest.NewRequest("GET", "/auth/restart", nil))
	if out.Code != 200 || !strings.Contains(out.Body.String(), `href="/auth/login">Sign in again`) || !strings.Contains(out.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("missing recovery action", out.Code)
	}
	for _, role := range []string{"insider-editor", "reader"} {
		login := httptest.NewRecorder()
		server.sessions.Create(login, &User{Author: Author{PersonID: role}, Roles: []string{role}})
		r := request.Clone(request.Context())
		r.AddCookie(login.Result().Cookies()[0])
		out = httptest.NewRecorder()
		routes.ServeHTTP(out, r)
		want := "/account"
		if role == "insider-editor" {
			want = "/studio"
		}
		if out.Code != 303 || out.Header().Get("Location") != want || len(out.Result().Cookies()) != 0 {
			t.Fatal("reloaded callback discarded existing session")
		}
	}
}

func TestOAuthOldCallbackPreservesNewAttempt(t *testing.T) {
	exchanges := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/token" {
			exchanges++
			io.WriteString(w, `{"access_token":"access"}`)
			return
		}
		io.WriteString(w, `{"data":{"id":"reader","roles":[]}}`)
	}))
	defer provider.Close()
	manager := NewSessionManager(true)
	config := OAuthConfig{BaseURL: provider.URL, ClientID: "client", RedirectURL: "https://insider.example/auth/callback"}
	start := httptest.NewRecorder()
	if err := manager.StartOAuth(start, httptest.NewRequest("GET", "/auth/login", nil), config); err != nil {
		t.Fatal(err)
	}
	redirect, _ := url.Parse(start.Header().Get("Location"))
	cookie := start.Result().Cookies()[0]
	if start.Header().Get("Cache-Control") != "no-store" || cookie.MaxAge != 600 {
		t.Fatal("login attempt may be cached or has wrong lifetime")
	}
	for _, state := range []string{"", "older-tab"} {
		r := httptest.NewRequest("GET", "/auth/callback?code=old&state="+state, nil)
		r.AddCookie(cookie)
		out := httptest.NewRecorder()
		if _, _, err := manager.CompleteOAuth(out, r, config, provider.Client()); !errors.Is(err, errOAuthAttemptUnavailable) || len(out.Result().Cookies()) != 0 || exchanges != 0 {
			t.Fatal("stale callback changed current attempt", err)
		}
	}
	good := httptest.NewRequest("GET", "/auth/callback?code=new&state="+url.QueryEscape(redirect.Query().Get("state")), nil)
	good.AddCookie(cookie)
	if u, _, err := manager.CompleteOAuth(httptest.NewRecorder(), good, config, provider.Client()); err != nil || u.PersonID != "reader" || exchanges != 1 {
		t.Fatal("new attempt did not survive stale callbacks", err)
	}
	if _, _, err := manager.CompleteOAuth(httptest.NewRecorder(), good, config, provider.Client()); !errors.Is(err, errOAuthAttemptUnavailable) || exchanges != 1 {
		t.Fatal("callback replay exchanged code")
	}
	start = httptest.NewRecorder()
	if err := manager.StartOAuth(start, httptest.NewRequest("GET", "/auth/login", nil), config); err != nil {
		t.Fatal(err)
	}
	redirect, _ = url.Parse(start.Header().Get("Location"))
	good = httptest.NewRequest("GET", "/auth/callback?code=expired&state="+url.QueryEscape(redirect.Query().Get("state")), nil)
	good.AddCookie(start.Result().Cookies()[0])
	manager.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
	if _, _, err := manager.CompleteOAuth(httptest.NewRecorder(), good, config, provider.Client()); !errors.Is(err, errOAuthAttemptUnavailable) || exchanges != 1 {
		t.Fatal("accepted expired sign-in attempt")
	}
}
