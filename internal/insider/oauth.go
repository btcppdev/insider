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
	TokenKey     string
}

type oauthAttempt struct {
	State     string
	Verifier  string
	ReturnTo  string
	ExpiresAt time.Time
}

var errOAuthAttemptUnavailable = errors.New("OAuth sign-in attempt is missing or expired")

type session struct {
	User        *User
	CSRF        string
	ExpiresAt   time.Time
	VerifiedAt  time.Time
	TokenCipher []byte
}

type SessionManager struct {
	persistence sessionPersistence
	UserAllowed func(context.Context, *User) (bool, error)
	mu          sync.Mutex
	sessions    map[string]session
	attempts    map[string]oauthAttempt
	secure      bool
	now         func() time.Time
	oauth       OAuthConfig
	httpClient  *http.Client
	renewLocks  [64]sync.Mutex
}

func NewSessionManager(secure bool) *SessionManager {
	return &SessionManager{sessions: make(map[string]session), attempts: make(map[string]oauthAttempt), secure: secure, now: time.Now}
}

func (manager *SessionManager) StartOAuth(w http.ResponseWriter, r *http.Request, config OAuthConfig) error {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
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
	if len(config.TokenKey) >= 32 {
		query.Set("scope", "identity:self:read profile:self:read offline_access")
	}
	http.Redirect(w, r, strings.TrimRight(config.BaseURL, "/")+"/oauth/authorize?"+query.Encode(), http.StatusSeeOther)
	return nil
}

func (manager *SessionManager) CompleteOAuth(w http.ResponseWriter, r *http.Request, config OAuthConfig, client *http.Client) (*User, string, error) {
	cookie, err := r.Cookie("insider_oauth")
	state := r.URL.Query().Get("state")
	if err != nil || cookie.Value == "" || state == "" {
		return nil, "", errOAuthAttemptUnavailable
	}
	var attempt oauthAttempt
	var ok bool
	if manager.persistence != nil {
		attempt, err = manager.persistence.takeOAuthAttempt(r.Context(), cookie.Value, state)
		ok = err == nil
	} else {
		manager.mu.Lock()
		attempt, ok = manager.attempts[cookie.Value]
		if ok && attempt.State == state {
			delete(manager.attempts, cookie.Value)
		} else {
			ok = false
		}
		manager.mu.Unlock()
	}
	// An older tab must not consume or clear a newer tab's login attempt.
	if !ok || state != attempt.State {
		return nil, "", errOAuthAttemptUnavailable
	}
	manager.expireCookie(w, "insider_oauth")
	if !manager.now().Before(attempt.ExpiresAt) {
		return nil, "", errOAuthAttemptUnavailable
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
	token, err := exchangeSessionToken(r.Context(), client, config, values)
	if err != nil {
		return nil, "", err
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
	var credentials *sessionOAuthToken
	if len(config.TokenKey) >= 32 {
		if token.RefreshToken == "" || token.ExpiresIn <= 0 {
			return nil, "", errors.New("bitcoin++ did not grant remembered sign-in; allow offline_access for this OAuth client and sign in again")
		}
		token.ExpiresAt = manager.now().Add(time.Duration(token.ExpiresIn) * time.Second)
		credentials = &token
	}
	if err := manager.createSession(r.Context(), w, user, credentials, config); err != nil {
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
	response, err := sessionHTTPClient(client).Do(request)
	if err != nil {
		return nil, fmt.Errorf("load bitcoin++ profile: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			return nil, errSessionAuthorization
		}
		return nil, fmt.Errorf("load bitcoin++ profile: %s", response.Status)
	}
	var payload struct {
		Data struct {
			ID         string   `json:"id"`
			PublicID   string   `json:"public_id"`
			ProfileURL string   `json:"profile_url"`
			Name       string   `json:"name"`
			Photo      string   `json:"photo"`
			AvatarURL  string   `json:"avatar_url"`
			Roles      []string `json:"roles"`
			Emails     []struct {
				Email      string `json:"email"`
				IsPrimary  bool   `json:"is_primary"`
				VerifiedAt string `json:"verified_at"`
			} `json:"emails"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode bitcoin++ profile: %w", err)
	}
	if payload.Data.ID == "" {
		return nil, errSessionAuthorization
	}
	photoValue := payload.Data.AvatarURL
	if strings.TrimSpace(photoValue) == "" {
		photoValue = payload.Data.Photo
	}
	photo := bitcoinPlusPlusPhotoURL(baseURL, photoValue)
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
	return manager.createSession(ctx, w, user, nil, OAuthConfig{})
}

func (manager *SessionManager) createSession(ctx context.Context, w http.ResponseWriter, user *User, credentials *sessionOAuthToken, config OAuthConfig) error {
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
	lifetime := time.Hour
	if credentials != nil {
		var err error
		item.TokenCipher, err = encryptSessionToken(config, id, user.PersonID, *credentials)
		if err != nil {
			return err
		}
		lifetime = rememberedSessionLifetime
		item.ExpiresAt, item.VerifiedAt = manager.now().Add(lifetime), manager.now()
	}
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
	manager.setCookie(w, "insider_session", id, lifetime)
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
	if len(current.TokenCipher) > 0 && !manager.now().Before(current.VerifiedAt.Add(sessionVerificationInterval)) {
		current, err = manager.renewSession(r.Context(), cookie.Value)
		if err != nil || current.User == nil || !manager.now().Before(current.ExpiresAt) {
			return nil, ""
		}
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
