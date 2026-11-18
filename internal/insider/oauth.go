package insider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type OAuthConfig struct {
	BaseURL      string
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

type oauthAttempt struct {
	State     string
	Verifier  string
	ReturnTo  string
	ExpiresAt time.Time
}

type session struct {
	User      *User
	CSRF      string
	ExpiresAt time.Time
}

type SessionManager struct {
	persistence sessionPersistence
	UserAllowed func(context.Context, *User) (bool, error)
	mu          sync.Mutex
	sessions    map[string]session
	attempts    map[string]oauthAttempt
	secure      bool
	now         func() time.Time
}

func NewSessionManager(secure bool) *SessionManager {
	return &SessionManager{sessions: make(map[string]session), attempts: make(map[string]oauthAttempt), secure: secure, now: time.Now}
}

func (manager *SessionManager) StartOAuth(w http.ResponseWriter, r *http.Request, config OAuthConfig) error {
	if config.ClientID == "" {
		return errors.New("bitcoin++ OAuth client is not configured")
	}
	state, verifier, attemptID := secureRandom(32), secureRandom(48), secureRandom(32)
	attempt := oauthAttempt{State: state, Verifier: verifier, ReturnTo: safeReturnTo(r.URL.Query().Get("return_to")), ExpiresAt: manager.now().Add(10 * time.Minute)}
	if manager.persistence != nil {
		if err := manager.persistence.putOAuthAttempt(r.Context(), attemptID, attempt); err != nil {
			return err
		}
	} else {
		manager.mu.Lock()
		manager.attempts[attemptID] = attempt
		manager.pruneLocked()
		manager.mu.Unlock()
	}
	manager.setCookie(w, "insider_oauth", attemptID, 10*time.Minute)
	challengeBytes := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"response_type": {"code"}, "client_id": {config.ClientID}, "redirect_uri": {config.RedirectURL},
		"scope": {"identity:self:read profile:self:read"}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challengeBytes[:])}, "code_challenge_method": {"S256"},
	}
	http.Redirect(w, r, strings.TrimRight(config.BaseURL, "/")+"/oauth/authorize?"+query.Encode(), http.StatusSeeOther)
	return nil
}

func (manager *SessionManager) CompleteOAuth(w http.ResponseWriter, r *http.Request, config OAuthConfig, client *http.Client) (*User, string, error) {
	cookie, err := r.Cookie("insider_oauth")
	if err != nil {
		return nil, "", errors.New("OAuth attempt cookie is missing")
	}
	var attempt oauthAttempt
	var ok bool
	if manager.persistence != nil {
		attempt, err = manager.persistence.takeOAuthAttempt(r.Context(), cookie.Value)
		ok = err == nil
	} else {
		manager.mu.Lock()
		attempt, ok = manager.attempts[cookie.Value]
		delete(manager.attempts, cookie.Value)
		manager.mu.Unlock()
	}
	manager.expireCookie(w, "insider_oauth")
	if !ok || !manager.now().Before(attempt.ExpiresAt) || r.URL.Query().Get("state") != attempt.State {
		return nil, "", errors.New("OAuth state is invalid or expired")
	}
	if oauthError := r.URL.Query().Get("error"); oauthError != "" {
		return nil, "", fmt.Errorf("OAuth authorization failed: %s", oauthError)
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		return nil, "", errors.New("OAuth authorization code is missing")
	}
	values := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {config.RedirectURL},
		"client_id": {config.ClientID}, "code_verifier": {attempt.Verifier},
	}
	request, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, strings.TrimRight(config.BaseURL, "/")+"/oauth/token", strings.NewReader(values.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if config.ClientSecret != "" {
		request.SetBasicAuth(config.ClientID, config.ClientSecret)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, "", fmt.Errorf("exchange OAuth code: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return nil, "", fmt.Errorf("exchange OAuth code: %s: %s", response.Status, strings.TrimSpace(string(body)))
	}
	var token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(response.Body).Decode(&token); err != nil {
		return nil, "", fmt.Errorf("decode OAuth token: %w", err)
	}
	user, err := fetchBitcoinPlusPlusProfile(r.Context(), client, config.BaseURL, token.AccessToken)
	if err != nil {
		return nil, "", err
	}
	if manager.UserAllowed != nil {
		allowed, err := manager.UserAllowed(r.Context(), user)
		if err != nil || !allowed {
			return nil, "", errors.New("account is unavailable")
		}
	}
	if err := manager.CreateContext(r.Context(), w, user); err != nil {
		return nil, "", err
	}
	return user, attempt.ReturnTo, nil
}

func safeReturnTo(candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || len(candidate) > 2_000 || !strings.HasPrefix(candidate, "/") || strings.HasPrefix(candidate, "//") {
		return ""
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Path == "" {
		return ""
	}
	return parsed.RequestURI()
}

func fetchBitcoinPlusPlusProfile(ctx context.Context, client *http.Client, baseURL, token string) (*User, error) {
	request, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/v1/me", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("load bitcoin++ profile: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("load bitcoin++ profile: %s", response.Status)
	}
	var payload struct {
		Data struct {
			ID         string   `json:"id"`
			PublicID   string   `json:"public_id"`
			ProfileURL string   `json:"profile_url"`
			Name       string   `json:"name"`
			Photo      string   `json:"photo"`
			Roles      []string `json:"roles"`
			Emails     []struct {
				Email      string `json:"email"`
				IsPrimary  bool   `json:"is_primary"`
				VerifiedAt string `json:"verified_at"`
			} `json:"emails"`
		} `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode bitcoin++ profile: %w", err)
	}
	photo := resolveRemoteURL(baseURL, payload.Data.Photo)
	profileURL := resolveRemoteURL(baseURL, payload.Data.ProfileURL)
	primaryEmail := ""
	for _, candidate := range payload.Data.Emails {
		if candidate.IsPrimary && strings.TrimSpace(candidate.VerifiedAt) != "" {
			primaryEmail = normalizeEmail(candidate.Email)
			break
		}
	}
	return &User{Author: Author{PersonID: payload.Data.ID, PublicID: payload.Data.PublicID, Name: payload.Data.Name, PhotoURL: photo, ProfileURL: profileURL}, Email: primaryEmail, Roles: payload.Data.Roles, Membership: MemberNone}, nil
}

func (manager *SessionManager) Create(w http.ResponseWriter, user *User) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = manager.CreateContext(ctx, w, user)
}

func cloneSessionUser(user *User) *User {
	if user == nil {
		return nil
	}
	copy := *user
	copy.Roles = append([]string(nil), user.Roles...)
	copy.EntitledPublicationIDs = append([]string(nil), user.EntitledPublicationIDs...)
	return &copy
}

func (manager *SessionManager) CreateContext(ctx context.Context, w http.ResponseWriter, user *User) error {
	if user == nil {
		return errors.New("session user is required")
	}
	user = cloneSessionUser(user)
	check := func() error {
		if manager.UserAllowed != nil {
			allowed, err := manager.UserAllowed(ctx, user)
			if err != nil {
				return err
			}
			if !allowed {
				return ErrAccountDeleted
			}
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	id := secureRandom(32)
	user.AccessToken, user.RefreshToken = "", ""
	item := session{User: user, CSRF: secureRandom(32), ExpiresAt: manager.now().Add(time.Hour)}
	if manager.persistence != nil {
		if err := manager.persistence.putSession(ctx, id, item); err != nil {
			return err
		}
	} else {
		manager.mu.Lock()
		manager.sessions[id] = item
		manager.pruneLocked()
		manager.mu.Unlock()
	}
	// Close deletion between the first check and insertion, including a sweep
	// whose snapshot was taken just before this session appeared.
	if err := check(); err != nil {
		_ = manager.deleteSession(ctx, id)
		return err
	}
	manager.setCookie(w, "insider_session", id, time.Hour)
	return nil
}

// Every replica checks its own inactive sessions against durable account state.
// A database outage denies requests elsewhere but does not erase live sessions.
func (manager *SessionManager) PruneUnavailable(ctx context.Context) error {
	if manager.persistence != nil {
		return manager.persistence.pruneSessions(ctx, manager.now())
	}
	manager.mu.Lock()
	manager.pruneLocked()
	snapshot := make(map[string]session, len(manager.sessions))
	for id, item := range manager.sessions {
		snapshot[id] = item
	}
	manager.mu.Unlock()
	if manager.UserAllowed == nil {
		return nil
	}
	for id, item := range snapshot {
		allowed, err := manager.UserAllowed(ctx, item.User)
		if err != nil {
			return err
		}
		if !allowed {
			manager.mu.Lock()
			delete(manager.sessions, id)
			manager.mu.Unlock()
		}
	}
	return nil
}

func (manager *SessionManager) Current(r *http.Request) (*User, string) {
	cookie, err := r.Cookie("insider_session")
	if err != nil {
		return nil, ""
	}
	var current session
	var ok bool
	if manager.persistence != nil {
		current, err = manager.persistence.getSession(r.Context(), cookie.Value, manager.now())
		ok = err == nil
	} else {
		manager.mu.Lock()
		current, ok = manager.sessions[cookie.Value]
		manager.mu.Unlock()
	}
	if !ok || !manager.now().Before(current.ExpiresAt) {
		return nil, ""
	}
	if manager.UserAllowed != nil {
		allowed, err := manager.UserAllowed(r.Context(), current.User)
		if err != nil || !allowed {
			if err == nil {
				_ = manager.deleteSession(r.Context(), cookie.Value)
			}
			return nil, ""
		}
	}
	return cloneSessionUser(current.User), current.CSRF
}

func (manager *SessionManager) Logout(w http.ResponseWriter, r *http.Request) error {
	if cookie, err := r.Cookie("insider_session"); err == nil {
		if err := manager.deleteSession(r.Context(), cookie.Value); err != nil {
			return err
		}
	}
	manager.expireCookie(w, "insider_session")
	return nil
}

func (manager *SessionManager) deleteSession(ctx context.Context, id string) error {
	if manager.persistence != nil {
		return manager.persistence.deleteSession(ctx, id)
	}
	manager.mu.Lock()
	delete(manager.sessions, id)
	manager.mu.Unlock()
	return nil
}

func (manager *SessionManager) setCookie(w http.ResponseWriter, name, value string, lifetime time.Duration) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: manager.secure, SameSite: http.SameSiteLaxMode, MaxAge: int(lifetime.Seconds())})
}

func (manager *SessionManager) expireCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Path: "/", HttpOnly: true, Secure: manager.secure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

func (manager *SessionManager) pruneLocked() {
	now := manager.now()
	for id, item := range manager.sessions {
		if now.After(item.ExpiresAt) {
			delete(manager.sessions, id)
		}
	}
	for id, item := range manager.attempts {
		if now.After(item.ExpiresAt) {
			delete(manager.attempts, id)
		}
	}
}

func secureRandom(size int) string {
	value := make([]byte, size)
	_, _ = rand.Read(value)
	return base64.RawURLEncoding.EncodeToString(value)
}

func resolveRemoteURL(baseURL, candidate string) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return ""
	}
	reference, err := url.Parse(candidate)
	if err != nil {
		return ""
	}
	if reference.IsAbs() {
		return reference.String()
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return base.ResolveReference(reference).String()
}
