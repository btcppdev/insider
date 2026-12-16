package insider

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type YouTubeConfig struct{ ClientID, ClientSecret, ChannelID, TokenKey string }

var youtubeChannelID = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
var youtubeVideoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

func (c YouTubeConfig) Enabled() bool {
	return c.ClientID != "" && c.ClientSecret != "" && youtubeChannelID.MatchString(c.ChannelID) && len(c.TokenKey) >= 32
}
func (c YouTubeConfig) Validate() error {
	// The intended channel can be pinned before OAuth credentials are installed.
	if c.ClientID == "" && c.ClientSecret == "" && c.TokenKey == "" && (c.ChannelID == "" || youtubeChannelID.MatchString(c.ChannelID)) {
		return nil
	}
	if c.Enabled() {
		return nil
	}
	return errors.New("configure INSIDER_YOUTUBE_CLIENT_ID, INSIDER_YOUTUBE_CLIENT_SECRET, INSIDER_YOUTUBE_CHANNEL_ID, and a 32-character INSIDER_YOUTUBE_TOKEN_KEY together")
}

type YouTubePublisher struct {
	Config                               YouTubeConfig
	Store                                YouTubeStore
	HTTP                                 *http.Client
	ReadChunk                            func(context.Context, YouTubeUpload, int64, int64) ([]byte, string, error)
	apiBase, tokenEndpoint, authEndpoint string
	tokenMu                              sync.Mutex
	accessToken, tokenIdentity           string
	tokenExpires                         time.Time
}
type youtubeToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (y *YouTubePublisher) api() string {
	if y.apiBase != "" {
		return y.apiBase
	}
	return "https://www.googleapis.com"
}
func (y *YouTubePublisher) httpClient() *http.Client {
	client := http.Client{Timeout: 60 * time.Second}
	if y.HTTP != nil {
		client = *y.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}
func (y *YouTubePublisher) token(ctx context.Context, values url.Values) (youtubeToken, error) {
	values.Set("client_id", y.Config.ClientID)
	values.Set("client_secret", y.Config.ClientSecret)
	endpoint := y.tokenEndpoint
	if endpoint == "" {
		endpoint = "https://oauth2.googleapis.com/token"
	}
	r, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return youtubeToken{}, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := y.httpClient().Do(r)
	if err != nil {
		return youtubeToken{}, errors.New("YouTube authorization is unavailable")
	}
	defer response.Body.Close()
	var token youtubeToken
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&token) != nil || token.AccessToken == "" {
		return token, errors.New("YouTube authorization failed; reconnect the Insider channel")
	}
	return token, nil
}
func (y *YouTubePublisher) tokenCipher() (cipher.AEAD, error) {
	key := sha256.Sum256([]byte("insider-youtube-token\x00" + y.Config.TokenKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func (y *YouTubePublisher) encryptToken(token string) ([]byte, error) {
	box, err := y.tokenCipher()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, box.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	return box.Seal(nonce, nonce, []byte(token), []byte(y.Config.ChannelID)), nil
}
func (y *YouTubePublisher) decryptToken(raw []byte) (string, error) {
	box, err := y.tokenCipher()
	if err != nil {
		return "", err
	}
	if len(raw) < box.NonceSize() {
		return "", errors.New("invalid YouTube token")
	}
	plain, err := box.Open(nil, raw[:box.NonceSize()], raw[box.NonceSize():], []byte(y.Config.ChannelID))
	return string(plain), err
}
func (y *YouTubePublisher) access(ctx context.Context, c *YouTubeConnection) (string, error) {
	y.tokenMu.Lock()
	defer y.tokenMu.Unlock()
	identity := fmt.Sprintf("%x", sha256.Sum256(c.RefreshCipher))
	if y.tokenIdentity == identity && time.Now().Add(time.Minute).Before(y.tokenExpires) {
		return y.accessToken, nil
	}
	refresh, err := y.decryptToken(c.RefreshCipher)
	if err != nil {
		return "", errors.New("YouTube credentials could not be read; reconnect the channel")
	}
	token, err := y.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	if err != nil {
		return "", err
	}
	y.accessToken, y.tokenIdentity, y.tokenExpires = token.AccessToken, identity, time.Now().Add(time.Duration(token.ExpiresIn)*time.Second)
	return token.AccessToken, nil
}
func (y *YouTubePublisher) channel(ctx context.Context, token string) (string, string, error) {
	r, _ := http.NewRequestWithContext(ctx, "GET", y.api()+"/youtube/v3/channels?part=snippet&mine=true", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	response, err := y.httpClient().Do(r)
	if err != nil {
		return "", "", errors.New("could not verify the YouTube channel")
	}
	defer response.Body.Close()
	var result struct {
		Items []struct {
			ID      string `json:"id"`
			Snippet struct {
				Title string `json:"title"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&result) != nil || len(result.Items) != 1 {
		return "", "", errors.New("select the Insider channel when authorizing YouTube")
	}
	if result.Items[0].ID != y.Config.ChannelID {
		return "", "", errors.New("that is not the configured Insider channel; the connection was not saved")
	}
	return result.Items[0].ID, result.Items[0].Snippet.Title, nil
}

func (server *Server) youtubeSettings(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	var connection *YouTubeConnection
	if server.youtube != nil {
		connection, _ = server.youtube.Store.YouTubeConnection(r.Context())
	}
	server.render(w, r, "youtube.tmpl", pageData{Title: "YouTube · Insider Studio", User: user, YouTubeConnection: connection, YouTubeConfigured: server.youtube != nil && server.youtube.Config.Enabled(), YouTubeChannelID: server.config.YouTube.ChannelID, Notice: r.URL.Query().Get("notice")})
}
func (server *Server) connectYouTube(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	y := server.youtube
	if y == nil || !y.Config.Enabled() {
		http.Error(w, "YouTube connection is not configured", 503)
		return
	}
	id, state, verifier := secureRandom(32), secureRandom(32), secureRandom(48)
	attempt := oauthAttempt{State: state, Verifier: verifier, ReturnTo: user.PersonID, ExpiresAt: time.Now().Add(10 * time.Minute)}
	if server.sessions.persistence != nil {
		if err := server.sessions.persistence.putOAuthAttempt(r.Context(), "youtube:"+id, attempt); err != nil {
			server.internalError(w, err)
			return
		}
	} else {
		server.sessions.mu.Lock()
		server.sessions.attempts["youtube:"+id] = attempt
		server.sessions.mu.Unlock()
	}
	server.sessions.setCookie(w, "insider_youtube_oauth", id, 10*time.Minute)
	digest := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {y.Config.ClientID}, "redirect_uri": {strings.TrimRight(server.config.BaseURL, "/") + "/auth/youtube/callback"}, "response_type": {"code"}, "scope": {"https://www.googleapis.com/auth/youtube.upload https://www.googleapis.com/auth/youtube.readonly https://www.googleapis.com/auth/youtube.force-ssl"}, "access_type": {"offline"}, "prompt": {"consent select_account"}, "state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "code_challenge_method": {"S256"}}
	endpoint := y.authEndpoint
	if endpoint == "" {
		endpoint = "https://accounts.google.com/o/oauth2/v2/auth"
	}
	http.Redirect(w, r, endpoint+"?"+query.Encode(), 303)
}
func (server *Server) youtubeCallback(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	y := server.youtube
	if y == nil || !y.Config.Enabled() {
		http.Error(w, "YouTube connection is not configured", 503)
		return
	}
	cookie, err := r.Cookie("insider_youtube_oauth")
	if err != nil {
		http.Error(w, "YouTube connection expired", 400)
		return
	}
	server.sessions.expireCookie(w, "insider_youtube_oauth")
	var attempt oauthAttempt
	if server.sessions.persistence != nil {
		attempt, err = server.sessions.persistence.takeOAuthAttempt(r.Context(), "youtube:"+cookie.Value, r.URL.Query().Get("state"))
	} else {
		server.sessions.mu.Lock()
		attempt = server.sessions.attempts["youtube:"+cookie.Value]
		delete(server.sessions.attempts, "youtube:"+cookie.Value)
		server.sessions.mu.Unlock()
	}
	if err != nil || !time.Now().Before(attempt.ExpiresAt) || attempt.State != r.URL.Query().Get("state") || attempt.ReturnTo != user.PersonID || r.URL.Query().Get("code") == "" {
		http.Error(w, "YouTube authorization was declined or expired", 400)
		return
	}
	token, err := y.token(r.Context(), url.Values{"grant_type": {"authorization_code"}, "code": {r.URL.Query().Get("code")}, "redirect_uri": {strings.TrimRight(server.config.BaseURL, "/") + "/auth/youtube/callback"}, "code_verifier": {attempt.Verifier}})
	if err == nil && token.RefreshToken == "" {
		err = errors.New("YouTube did not grant background access; reconnect and approve offline access")
	}
	var id, name string
	if err == nil {
		id, name, err = y.channel(r.Context(), token.AccessToken)
	}
	var encrypted []byte
	if err == nil {
		encrypted, err = y.encryptToken(token.RefreshToken)
	}
	if err == nil {
		err = y.Store.SaveYouTubeConnection(r.Context(), &YouTubeConnection{ChannelID: id, ChannelName: name, RefreshCipher: encrypted, ConnectedAt: time.Now().UTC()})
	}
	if err != nil {
		http.Redirect(w, r, "/studio/youtube?notice="+url.QueryEscape(err.Error()), 303)
		return
	}
	http.Redirect(w, r, "/studio/youtube?notice="+url.QueryEscape("Insider’s YouTube channel is connected."), 303)
}
func (server *Server) disconnectYouTube(w http.ResponseWriter, r *http.Request) {
	if server.requireEditor(w, r) == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	if server.youtube != nil {
		if err := server.youtube.Store.SaveYouTubeConnection(r.Context(), nil); err != nil {
			server.internalError(w, err)
			return
		}
	}
	http.Redirect(w, r, "/studio/youtube?notice="+url.QueryEscape("Insider’s YouTube connection was removed."), 303)
}
