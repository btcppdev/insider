package insider

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (server *Server) xSettings(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	var connection *XConnection
	mediaUploads := false
	if server.xAuthorization != nil {
		var err error
		connection, err = server.xAuthorization.Store.XConnection(r.Context())
		if err != nil && !errors.Is(err, ErrNotFound) {
			server.internalError(w, err)
			return
		}
		if connection != nil {
			if token, err := server.xAuthorization.decryptToken(connection); err == nil {
				mediaUploads = xContainsScopes(token.Scope, "media")
			}
		}
	}
	server.render(w, r, "x.tmpl", pageData{Title: "X · Insider Studio", User: user, StudioSection: "X account", XConnection: connection, XMediaUploads: mediaUploads, XConfigured: server.xAuthorization != nil && server.xAuthorization.Config.Enabled(), XUsername: server.config.X.Username, Notice: r.URL.Query().Get("notice")})
}
func (server *Server) xEditorAction(w http.ResponseWriter, r *http.Request) *User {
	user := server.requireEditor(w, r)
	if user == nil {
		return nil
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return nil
	}
	if server.xAuthorization == nil || !server.xAuthorization.Config.Enabled() {
		http.Error(w, "X connection is not configured", 503)
		return nil
	}
	return user
}
func (server *Server) connectX(w http.ResponseWriter, r *http.Request) {
	user := server.xEditorAction(w, r)
	if user == nil {
		return
	}
	x := server.xAuthorization
	id, state, verifier := secureRandom(32), secureRandom(32), secureRandom(48)
	attempt := oauthAttempt{State: state, Verifier: verifier, ReturnTo: user.PersonID, ExpiresAt: time.Now().Add(10 * time.Minute)}
	if server.sessions.persistence != nil {
		if err := server.sessions.persistence.putOAuthAttempt(r.Context(), "x:"+id, attempt); err != nil {
			server.internalError(w, err)
			return
		}
	} else {
		server.sessions.mu.Lock()
		server.sessions.attempts["x:"+id] = attempt
		server.sessions.mu.Unlock()
	}
	server.sessions.setCookie(w, "insider_x_oauth", id, 10*time.Minute)
	digest := sha256.Sum256([]byte(verifier))
	query := url.Values{"client_id": {x.Config.ClientID}, "redirect_uri": {strings.TrimRight(server.config.BaseURL, "/") + "/auth/x/callback"}, "response_type": {"code"}, "scope": {xOAuthScopes}, "state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "code_challenge_method": {"S256"}}
	endpoint := x.authEndpoint
	if endpoint == "" {
		endpoint = "https://x.com/i/oauth2/authorize"
	}
	http.Redirect(w, r, endpoint+"?"+query.Encode(), http.StatusSeeOther)
}
func (server *Server) xCallback(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	x := server.xAuthorization
	if x == nil || !x.Config.Enabled() {
		http.Error(w, "X connection is not configured", 503)
		return
	}
	cookie, err := r.Cookie("insider_x_oauth")
	if err != nil {
		http.Error(w, "X connection expired", 400)
		return
	}
	server.sessions.expireCookie(w, "insider_x_oauth")
	var attempt oauthAttempt
	if server.sessions.persistence != nil {
		attempt, err = server.sessions.persistence.takeOAuthAttempt(r.Context(), "x:"+cookie.Value, r.URL.Query().Get("state"))
	} else {
		server.sessions.mu.Lock()
		attempt = server.sessions.attempts["x:"+cookie.Value]
		delete(server.sessions.attempts, "x:"+cookie.Value)
		server.sessions.mu.Unlock()
	}
	if err != nil || !time.Now().Before(attempt.ExpiresAt) || subtle.ConstantTimeCompare([]byte(attempt.State), []byte(r.URL.Query().Get("state"))) != 1 || attempt.ReturnTo != user.PersonID || r.URL.Query().Get("code") == "" || r.URL.Query().Get("error") != "" {
		http.Error(w, "X authorization was declined or expired", 400)
		return
	}
	token, err := x.token(r.Context(), url.Values{"grant_type": {"authorization_code"}, "code": {r.URL.Query().Get("code")}, "redirect_uri": {strings.TrimRight(server.config.BaseURL, "/") + "/auth/x/callback"}, "code_verifier": {attempt.Verifier}})
	if err == nil && (token.RefreshToken == "" || !xHasScopes(token.Scope)) {
		err = errors.New("X did not grant publishing, media uploads, and offline access; reconnect and approve the requested permissions")
	}
	var connection *XConnection
	if err == nil {
		connection, err = x.identity(r.Context(), token.AccessToken)
	}
	if err == nil {
		connection.TokenCipher, err = x.encryptToken(connection.UserID, token)
		connection.ConnectedAt = time.Now().UTC()
		connection.ExpiresAt = connection.ConnectedAt.Add(time.Duration(token.ExpiresIn) * time.Second)
	}
	if err == nil {
		err = x.Store.SaveXConnection(r.Context(), connection)
	}
	if err != nil {
		server.xNotice(w, r, err.Error())
		return
	}
	server.xNotice(w, r, "@"+connection.Username+" is connected. Publishing is paused until you enable it.")
}
func (server *Server) xNotice(w http.ResponseWriter, r *http.Request, message string) {
	http.Redirect(w, r, "/studio/x?notice="+url.QueryEscape(message), http.StatusSeeOther)
}
func (server *Server) checkXConnection(w http.ResponseWriter, r *http.Request) {
	if server.xEditorAction(w, r) == nil {
		return
	}
	x := server.xAuthorization
	token, err := x.access(r.Context(), false)
	if err == nil {
		var identity *XConnection
		identity, err = x.identity(r.Context(), token)
		if err == nil {
			err = x.Store.UpdateXConnection(r.Context(), func(c *XConnection) error {
				if c.UserID != identity.UserID {
					return errors.New("the X account changed; reconnect before publishing")
				}
				return nil
			})
		}
	}
	if err != nil {
		server.xNotice(w, r, "X connection check failed: "+err.Error())
		return
	}
	server.xNotice(w, r, "@"+x.Config.Username+" is verified. This check did not publish anything; Article eligibility still needs a draft test.")
}
func (server *Server) setXPublishing(w http.ResponseWriter, r *http.Request) {
	if server.xEditorAction(w, r) == nil {
		return
	}
	x := server.xAuthorization
	enabled := r.PostForm.Get("enabled") == "true"
	var verified *XConnection
	var err error
	if enabled {
		var token string
		token, err = x.access(r.Context(), false)
		if err == nil {
			verified, err = x.identity(r.Context(), token)
		}
	}
	if err == nil {
		err = x.Store.UpdateXConnection(r.Context(), func(c *XConnection) error {
			if enabled && (verified == nil || c.UserID != verified.UserID || c.ReconnectRequired) {
				return errors.New("reconnect X before enabling publishing")
			}
			c.PublishingEnabled = enabled
			return nil
		})
	}
	if err != nil {
		server.xNotice(w, r, err.Error())
		return
	}
	message := "X publishing is paused."
	if enabled {
		message = "X publishing is enabled for @" + x.Config.Username + ". Scheduled and waiting X deliveries can now run."
	}
	server.xNotice(w, r, message)
}
func (server *Server) disconnectX(w http.ResponseWriter, r *http.Request) {
	if server.xEditorAction(w, r) == nil {
		return
	}
	if err := server.xAuthorization.Store.SaveXConnection(r.Context(), nil); err != nil {
		server.internalError(w, err)
		return
	}
	server.xNotice(w, r, "X is disconnected from Insider.")
}
