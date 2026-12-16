package insider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const rememberedSessionLifetime = 30 * 24 * time.Hour
const sessionVerificationInterval = 15 * time.Minute

var errSessionAuthorization = errors.New("bitcoin++ authorization ended; sign in again")
var errSessionProviderUnavailable = errors.New("bitcoin++ sign-in is temporarily unavailable")

type sessionOAuthToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	TokenType    string    `json:"token_type,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	ExpiresIn    int       `json:"expires_in,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func sessionHTTPClient(client *http.Client) *http.Client {
	copy := http.Client{Timeout: 15 * time.Second}
	if client != nil {
		copy = *client
	}
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}

func exchangeSessionToken(ctx context.Context, client *http.Client, config OAuthConfig, values url.Values) (sessionOAuthToken, error) {
	var token sessionOAuthToken
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(config.BaseURL, "/")+"/oauth/token", strings.NewReader(values.Encode()))
	if err != nil {
		return token, errSessionAuthorization
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if config.ClientSecret != "" {
		request.SetBasicAuth(config.ClientID, config.ClientSecret)
	}
	response, err := sessionHTTPClient(client).Do(request)
	// An ambiguous refresh may already have consumed the single-use token. Do
	// not retry it and accidentally revoke a successfully rotated token family.
	if err != nil {
		return token, errSessionAuthorization
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
		return token, errSessionProviderUnavailable
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if response.StatusCode != http.StatusOK || decoder.Decode(&token) != nil || ensureJSONEnd(decoder) != nil || token.AccessToken == "" || token.ExpiresIn < 0 || token.ExpiresIn > 24*3600 || (token.TokenType != "" && !strings.EqualFold(token.TokenType, "bearer")) {
		return token, errSessionAuthorization
	}
	if token.Scope != "" {
		scopes := strings.Fields(token.Scope)
		if !slices.Contains(scopes, "identity:self:read") || !slices.Contains(scopes, "profile:self:read") {
			return token, errSessionAuthorization
		}
	}
	return token, nil
}

func sessionTokenCipher(config OAuthConfig) (cipher.AEAD, error) {
	if len(config.TokenKey) < 32 {
		return nil, errSessionAuthorization
	}
	key := sha256.Sum256([]byte("insider-session-oauth\x00" + config.TokenKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sessionTokenBinding(config OAuthConfig, id, personID string) []byte {
	return []byte(config.BaseURL + "\x00" + config.ClientID + "\x00" + personID + "\x00" + id)
}

func encryptSessionToken(config OAuthConfig, id, personID string, token sessionOAuthToken) ([]byte, error) {
	box, err := sessionTokenCipher(config)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(token)
	if err != nil {
		return nil, err
	}
	return box.Seal(nonce, nonce, raw, sessionTokenBinding(config, id, personID)), nil
}

func decryptSessionToken(config OAuthConfig, id, personID string, data []byte) (sessionOAuthToken, error) {
	var token sessionOAuthToken
	box, err := sessionTokenCipher(config)
	if err != nil || len(data) < box.NonceSize() {
		return token, errSessionAuthorization
	}
	raw, err := box.Open(nil, data[:box.NonceSize()], data[box.NonceSize():], sessionTokenBinding(config, id, personID))
	if err != nil || json.Unmarshal(raw, &token) != nil || token.AccessToken == "" || token.RefreshToken == "" || token.ExpiresAt.IsZero() {
		return token, errSessionAuthorization
	}
	return token, nil
}

func (manager *SessionManager) renewSession(ctx context.Context, id string) (session, error) {
	now := manager.now()
	var authErr error
	update := func(item *session) error {
		if len(item.TokenCipher) == 0 || now.Before(item.VerifiedAt.Add(sessionVerificationInterval)) {
			return nil
		}
		invalidate := func() error {
			item.TokenCipher, item.ExpiresAt = nil, now
			authErr = errSessionAuthorization
			return nil
		}
		token, err := decryptSessionToken(manager.oauth, id, item.User.PersonID, item.TokenCipher)
		if err != nil {
			return invalidate()
		}
		if !now.Add(time.Minute).Before(token.ExpiresAt) {
			next, err := exchangeSessionToken(ctx, manager.httpClient, manager.oauth, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token.RefreshToken}, "client_id": {manager.oauth.ClientID}})
			if errors.Is(err, errSessionAuthorization) {
				return invalidate()
			}
			if err != nil {
				return err
			}
			if next.RefreshToken == "" || next.ExpiresIn <= 0 {
				return invalidate()
			}
			next.ExpiresAt = now.Add(time.Duration(next.ExpiresIn) * time.Second)
			token = next
			item.TokenCipher, err = encryptSessionToken(manager.oauth, id, item.User.PersonID, token)
			if err != nil {
				return invalidate()
			}
		}
		user, err := fetchBitcoinPlusPlusProfile(ctx, sessionHTTPClient(manager.httpClient), manager.oauth.BaseURL, token.AccessToken)
		if errors.Is(err, errSessionAuthorization) {
			return invalidate()
		}
		if err != nil {
			// Commit a rotated refresh token even if the following profile request
			// fails. Deny this request, then retry profile verification next time.
			authErr = errSessionProviderUnavailable
			return nil
		}
		if user.PersonID != item.User.PersonID {
			return invalidate()
		}
		user.Subscriber, user.SubscriberID = item.User.Subscriber, item.User.SubscriberID
		item.User, item.VerifiedAt = user, now
		return nil
	}
	var item session
	var err error
	if manager.persistence != nil {
		item, err = manager.persistence.updateSession(ctx, id, now, update)
	} else {
		// Only requests for the same lock stripe wait for a remote refresh.
		lock := &manager.renewLocks[int(sessionHash(id)[0])%len(manager.renewLocks)]
		lock.Lock()
		defer lock.Unlock()
		manager.mu.Lock()
		var exists bool
		item, exists = manager.sessions[id]
		manager.mu.Unlock()
		if !exists || !now.Before(item.ExpiresAt) {
			return session{}, errSessionAuthorization
		}
		err = update(&item)
		manager.mu.Lock()
		_, exists = manager.sessions[id]
		if !exists {
			err = errSessionAuthorization
		} else if err == nil {
			if !now.Before(item.ExpiresAt) {
				delete(manager.sessions, id)
			} else {
				manager.sessions[id] = item
			}
		}
		manager.mu.Unlock()
	}
	if err != nil {
		return session{}, err
	}
	return item, authErr
}
