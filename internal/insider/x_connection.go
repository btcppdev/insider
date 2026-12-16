package insider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const xOAuthPublishingScopes = "tweet.read tweet.write users.read offline.access"
const xOAuthScopes = xOAuthPublishingScopes + " media"

type XConfig struct{ ClientID, ClientSecret, Username, TokenKey string }

var xUsername = regexp.MustCompile(`^[A-Za-z0-9_]{1,15}$`)

func (c XConfig) Enabled() bool {
	return c.ClientID != "" && c.ClientSecret != "" && xUsername.MatchString(c.Username) && len(c.TokenKey) >= 32
}
func (c XConfig) Validate() error {
	if c.ClientID == "" && c.ClientSecret == "" && c.TokenKey == "" && (c.Username == "" || xUsername.MatchString(c.Username)) {
		return nil
	}
	if c.Enabled() {
		return nil
	}
	return errors.New("configure INSIDER_X_CLIENT_ID, INSIDER_X_CLIENT_SECRET, INSIDER_X_USERNAME, and a 32-character INSIDER_X_TOKEN_KEY together")
}

type XAuthorization struct {
	Config                               XConfig
	Store                                XConnectionStore
	HTTP                                 *http.Client
	apiBase, tokenEndpoint, authEndpoint string
}
type xOAuthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	Scope        string `json:"scope"`
	ExpiresIn    int    `json:"expires_in"`
}

var errXReconnect = errors.New("reconnect X to renew its authorization")

func (x *XAuthorization) httpClient() *http.Client {
	c := http.Client{Timeout: 20 * time.Second}
	if x.HTTP != nil {
		c = *x.HTTP
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
func (x *XAuthorization) token(ctx context.Context, values url.Values) (xOAuthToken, error) {
	endpoint := x.tokenEndpoint
	if endpoint == "" {
		endpoint = "https://api.x.com/2/oauth2/token"
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return xOAuthToken{}, errXReconnect
	}
	r.SetBasicAuth(x.Config.ClientID, x.Config.ClientSecret)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := x.httpClient().Do(r)
	// A lost refresh response may have rotated the credential. Never repeatedly
	// reuse it or log the provider response/token values.
	if err != nil {
		return xOAuthToken{}, errXReconnect
	}
	defer response.Body.Close()
	if response.StatusCode == 429 || response.StatusCode >= 500 {
		return xOAuthToken{}, errors.New("X authorization is temporarily unavailable; try again later")
	}
	var token xOAuthToken
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if response.StatusCode != http.StatusOK || decoder.Decode(&token) != nil || ensureJSONEnd(decoder) != nil || token.AccessToken == "" || !strings.EqualFold(token.TokenType, "bearer") || token.ExpiresIn <= 0 || token.ExpiresIn > 366*24*3600 {
		return xOAuthToken{}, errXReconnect
	}
	// Existing text-only authorizations may still refresh. Requesting the new
	// media scope requires an editor to reconnect, not a background refresh.
	if token.Scope != "" && !xContainsScopes(token.Scope, xOAuthPublishingScopes) {
		return xOAuthToken{}, errXReconnect
	}
	return token, nil
}
func xHasScopes(scopes string) bool {
	return xContainsScopes(scopes, xOAuthScopes)
}
func xContainsScopes(scopes, required string) bool {
	got := map[string]bool{}
	for _, scope := range strings.Fields(scopes) {
		got[scope] = true
	}
	for _, scope := range strings.Fields(required) {
		if !got[scope] {
			return false
		}
	}
	return true
}
func (x *XAuthorization) tokenCipher() (cipher.AEAD, error) {
	key := sha256.Sum256([]byte("insider-x-token\x00" + x.Config.TokenKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func (x *XAuthorization) encryptToken(userID string, token xOAuthToken) ([]byte, error) {
	box, err := x.tokenCipher()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(token)
	if err != nil {
		return nil, err
	}
	return box.Seal(nonce, nonce, raw, []byte(x.Config.ClientID+"\x00"+userID)), nil
}
func (x *XAuthorization) decryptToken(c *XConnection) (xOAuthToken, error) {
	box, err := x.tokenCipher()
	if err != nil {
		return xOAuthToken{}, err
	}
	if len(c.TokenCipher) < box.NonceSize() {
		return xOAuthToken{}, errXReconnect
	}
	raw, err := box.Open(nil, c.TokenCipher[:box.NonceSize()], c.TokenCipher[box.NonceSize():], []byte(x.Config.ClientID+"\x00"+c.UserID))
	if err != nil {
		return xOAuthToken{}, errXReconnect
	}
	var token xOAuthToken
	if json.Unmarshal(raw, &token) != nil || token.AccessToken == "" || token.RefreshToken == "" {
		return token, errXReconnect
	}
	return token, nil
}
func (x *XAuthorization) access(ctx context.Context, publishing bool) (string, error) {
	if x == nil || !x.Config.Enabled() {
		return "", ErrDestinationNotConfigured
	}
	var access string
	var authErr error
	err := x.Store.UpdateXConnection(ctx, func(c *XConnection) error {
		if !strings.EqualFold(c.Username, x.Config.Username) || c.ReconnectRequired || (publishing && !c.PublishingEnabled) {
			return ErrDestinationNotConfigured
		}
		token, err := x.decryptToken(c)
		if err != nil {
			c.ReconnectRequired = true
			authErr = errXReconnect
			return nil
		}
		if !time.Now().Add(2 * time.Minute).Before(c.ExpiresAt) {
			next, err := x.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token.RefreshToken}})
			if err != nil {
				if errors.Is(err, errXReconnect) {
					c.ReconnectRequired = true
					authErr = err
					return nil
				}
				return err
			}
			if next.RefreshToken == "" {
				next.RefreshToken = token.RefreshToken
			}
			if next.Scope == "" {
				next.Scope = token.Scope
			}
			c.TokenCipher, err = x.encryptToken(c.UserID, next)
			if err != nil {
				return err
			}
			c.ExpiresAt = time.Now().UTC().Add(time.Duration(next.ExpiresIn) * time.Second)
			token = next
		}
		access = token.AccessToken
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		err = ErrDestinationNotConfigured
	}
	if err != nil {
		return "", err
	}
	if authErr != nil {
		return "", fmt.Errorf("%w: %s", ErrDestinationNotConfigured, authErr)
	}
	return access, nil
}
func (x *XAuthorization) identity(ctx context.Context, token string) (*XConnection, error) {
	base := x.apiBase
	if base == "" {
		base = "https://api.x.com"
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/2/users/me", nil)
	if err != nil {
		return nil, errors.New("could not verify the X account")
	}
	r.Header.Set("Authorization", "Bearer "+token)
	response, err := x.httpClient().Do(r)
	if err != nil {
		return nil, errors.New("could not verify the X account")
	}
	defer response.Body.Close()
	var result struct {
		Data struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Name     string `json:"name"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if response.StatusCode != 200 || decoder.Decode(&result) != nil || ensureJSONEnd(decoder) != nil || !xPostID.MatchString(result.Data.ID) || !strings.EqualFold(result.Data.Username, x.Config.Username) {
		return nil, fmt.Errorf("X must authorize @%s; check the selected account and permissions", x.Config.Username)
	}
	return &XConnection{UserID: result.Data.ID, Username: result.Data.Username, DisplayName: result.Data.Name}, nil
}
