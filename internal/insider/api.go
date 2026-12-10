package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	apiRead            = "insider:read"
	apiWrite           = "insider:write"
	apiReview          = "insider:review"
	apiSchedule        = "insider:schedule"
	apiAnalytics       = "insider:analytics"
	apiSubscriberRead  = "insider:subscriber:read"
	apiSubscriberWrite = "insider:subscriber:write"
)

type apiPrincipal struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Roles  []string `json:"roles"`
	Scope  string   `json:"scope"`
	Scopes []string `json:"scopes"`
}

type apiPrincipalKey struct{}

var errAPIAccessConflict = errors.New("the access policy conflicts with this publication's open-access campaign")

func (server *Server) editorialAPIRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1", server.apiIndex)
	mux.HandleFunc("GET /api/v1/{$}", server.apiIndex)
	mux.HandleFunc("GET /api/v1/openapi.json", server.apiOpenAPI)
	mux.HandleFunc("GET /api/v1/podcast", server.withAPIScope(apiRead, server.apiPodcast))
	mux.HandleFunc("PATCH /api/v1/podcast", server.withAPIScope(apiWrite, server.apiPodcast))
	mux.HandleFunc("POST /api/v1/podcast/check", server.withAPIScope(apiRead, server.apiPodcast))
	mux.HandleFunc("GET /api/v1/me", server.withAPIScope(apiRead, server.apiMe))
	mux.HandleFunc("GET /api/v1/templates", server.withAPIScope(apiRead, server.apiTemplates))
	mux.HandleFunc("GET /api/v1/templates/{id}", server.withAPIScope(apiRead, server.apiTemplates))
	mux.HandleFunc("POST /api/v1/templates", server.withAPIScope(apiWrite, server.apiTemplates))
	mux.HandleFunc("PATCH /api/v1/templates/{id}", server.withAPIScope(apiWrite, server.apiTemplates))
	mux.HandleFunc("POST /api/v1/templates/{id}/draft", server.withAPIScope(apiWrite, server.apiTemplates))
	mux.HandleFunc("GET /api/v1/stories", server.withAPIScope(apiRead, server.apiListStories))
	mux.HandleFunc("POST /api/v1/stories", server.withAPIScope(apiWrite, server.apiCreateStory))
	mux.HandleFunc("GET /api/v1/stories/{id}", server.withAPIScope(apiRead, server.apiGetStory))
	mux.HandleFunc("PATCH /api/v1/stories/{id}", server.withAPIScope(apiWrite, server.apiUpdateStory))
	mux.HandleFunc("POST /api/v1/stories/{id}/draft", server.withAPIScope(apiWrite, server.apiCreateStoryDraft))
	mux.HandleFunc("GET /api/v1/me/subscription", server.withSubscriberAPIScope(apiSubscriberRead, server.apiSubscription))
	mux.HandleFunc("POST /api/v1/me/subscription/cancel", server.withSubscriberAPIScope(apiSubscriberWrite, server.apiCancelSubscription))
	mux.HandleFunc("GET /api/v1/me/preferences", server.withSubscriberAPIScope(apiSubscriberRead, server.apiPreferences))
	mux.HandleFunc("PATCH /api/v1/me/preferences", server.withSubscriberAPIScope(apiSubscriberWrite, server.apiUpdatePreferences))
	mux.HandleFunc("GET /api/v1/me/receipts", server.withSubscriberAPIScope(apiSubscriberRead, server.apiReceipts))
	mux.HandleFunc("GET /api/v1/publications", server.withAPIScope(apiRead, server.apiListPublications))
	mux.HandleFunc("POST /api/v1/publications", server.withAPIScope(apiWrite, server.apiCreatePublication))
	mux.HandleFunc("GET /api/v1/publications/{id}", server.withAPIScope(apiRead, server.apiGetPublication))
	mux.HandleFunc("GET /api/v1/publications/{id}/reviews", server.withAPIScope(apiRead, server.apiDraftReview))
	mux.HandleFunc("POST /api/v1/publications/{id}/reviews", server.withAPIScope(apiReview, server.apiDraftReview))
	mux.HandleFunc("PATCH /api/v1/publications/{id}", server.withAPIScope(apiWrite, server.apiUpdatePublication))
	mux.HandleFunc("GET /api/v1/publications/{id}/source.md", server.withAPIScope(apiRead, server.apiPublicationSource))
	mux.HandleFunc("GET /api/v1/publications/{id}/preview", server.withAPIScope(apiRead, server.apiPreviewPublication))
	mux.HandleFunc("POST /api/v1/publications/{id}/review", server.withAPIScope(apiReview, server.apiSubmitReview))
	mux.HandleFunc("POST /api/v1/publications/{id}/revision", server.withAPIScope(apiReview, server.apiSuggestRevision))
	mux.HandleFunc("POST /api/v1/publications/{id}/revision/{action}", server.withAPIScope(apiReview, server.apiReviewRevision))
	mux.HandleFunc("POST /api/v1/publications/{id}/schedule", server.withAPIScope(apiSchedule, server.apiSchedulePublication))
	mux.HandleFunc("POST /api/v1/publications/{id}/unschedule", server.withAPIScope(apiSchedule, server.apiUnschedulePublication))
	mux.HandleFunc("GET /api/v1/publications/{id}/readiness", server.withAPIScope(apiRead, server.apiReadiness))
	mux.HandleFunc("GET /api/v1/publications/{id}/deliveries", server.withAPIScope(apiRead, server.apiDeliveries))
	mux.HandleFunc("GET /api/v1/publications/{id}/analytics", server.withAPIScope(apiAnalytics, server.apiPublicationAnalytics))
	// A private JSON API must not fall through to the public homepage or emit
	// HTML method errors. Resolve the matched pattern before serving it.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Request-ID", randomID())
		if _, pattern := mux.Handler(r); pattern == "" {
			var allowed []string
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPatch} {
				probe := new(http.Request)
				*probe = *r
				probe.Method = method
				if _, pattern := mux.Handler(probe); pattern != "" {
					allowed = append(allowed, method)
				}
			}
			if len(allowed) > 0 {
				w.Header().Set("Allow", strings.Join(allowed, ", "))
				apiError(w, http.StatusMethodNotAllowed, "method_not_allowed", "This route does not support that HTTP method.")
			} else {
				apiError(w, http.StatusNotFound, "not_found", "Unknown API route.")
			}
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (server *Server) withAPIScope(scope string, next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return server.withAPIIdentity(scope, true, next)
}

func (server *Server) withSubscriberAPIScope(scope string, next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return server.withAPIIdentity(scope, false, next)
}

func (server *Server) withAPIIdentity(scope string, editorial bool, next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := strings.Fields(r.Header.Get("Authorization"))
		if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") || len(auth[1]) > 4096 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Insider", scope="`+scope+`"`)
			apiError(w, http.StatusUnauthorized, "invalid_token", "A bitcoin++ API bearer token is required.")
			return
		}
		principal, status := server.verifyAPIToken(r.Context(), auth[1], scope)
		if status != http.StatusOK {
			switch status {
			case http.StatusUnauthorized:
				w.Header().Set("WWW-Authenticate", `Bearer realm="Insider", error="invalid_token"`)
				apiError(w, status, "invalid_token", "The token is invalid, expired or revoked.")
			case http.StatusForbidden:
				w.Header().Set("WWW-Authenticate", `Bearer realm="Insider", error="insufficient_scope", scope="`+scope+`"`)
				apiError(w, status, "insufficient_scope", "The token needs the "+scope+" permission.")
			case http.StatusTooManyRequests:
				w.Header().Set("Retry-After", "1")
				apiError(w, status, "rate_limited", "Too many requests for this token. Retry with backoff.")
			default:
				apiError(w, http.StatusServiceUnavailable, "identity_unavailable", "Unable to verify API access with bitcoin++.")
			}
			return
		}
		user := &User{Author: Author{PersonID: principal.ID, Name: principal.Name}, Roles: principal.Roles}
		if editorial && !user.CanReport() {
			apiError(w, http.StatusForbidden, "editorial_role_required", "An Insider reporter or editor role is required.")
			return
		}
		deleted, err := server.store.AccountDeleted(r.Context(), user.PersonID)
		if err != nil {
			apiError(w, http.StatusServiceUnavailable, "account_unavailable", "Unable to verify account access.")
			return
		}
		if deleted {
			apiError(w, http.StatusUnauthorized, "account_unavailable", "This account is unavailable.")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), apiPrincipalKey{}, principal)), user)
	}
}

func (server *Server) verifyAPIToken(ctx context.Context, token, scope string) (*apiPrincipal, int) {
	base := strings.TrimRight(server.config.BitcoinPlusPlus, "/")
	if base == "" {
		return nil, http.StatusServiceUnavailable
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/me/insider?scope="+url.QueryEscape(scope), nil)
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	// Never forward a credential through an identity endpoint redirect.
	client := *server.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusTooManyRequests {
		return nil, response.StatusCode
	}
	if response.StatusCode != http.StatusOK {
		return nil, http.StatusServiceUnavailable
	}
	var envelope struct {
		Data apiPrincipal `json:"data"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if decoder.Decode(&envelope) != nil || envelope.Data.ID == "" || envelope.Data.Name == "" || envelope.Data.Scope != scope {
		return nil, http.StatusServiceUnavailable
	}
	return &envelope.Data, http.StatusOK
}

func apiJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "meta": map[string]string{"request_id": w.Header().Get("X-Request-ID")}})
}

func apiError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}, "meta": map[string]string{"request_id": w.Header().Get("X-Request-ID")}})
}

func apiDecode(w http.ResponseWriter, r *http.Request, target any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		apiError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Use Content-Type: application/json.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			apiError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Requests must be at most 1 MiB.")
		} else {
			apiError(w, 400, "invalid_json", "Unable to read the request body.")
		}
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 || bytes.TrimSpace(body)[0] != '{' {
		apiError(w, 400, "invalid_json", "The request must be a JSON object.")
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		apiError(w, 400, "invalid_json", "Use valid JSON with documented fields and types.")
		return false
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		apiError(w, 400, "invalid_json", "Send exactly one JSON object.")
		return false
	}
	return true
}

func apiVersion(w http.ResponseWriter, r *http.Request, publication *Publication) (time.Time, bool) {
	value := r.Header.Get("If-Match")
	if value == "" {
		apiError(w, http.StatusPreconditionRequired, "version_required", "Send the publication's ETag in If-Match.")
		return time.Time{}, false
	}
	expected := `"` + publication.UpdatedAt.UTC().Format(time.RFC3339Nano) + `"`
	if value != expected {
		apiError(w, http.StatusPreconditionFailed, "version_conflict", "The publication changed. Fetch it again before retrying.")
		return time.Time{}, false
	}
	return publication.UpdatedAt, true
}

func (server *Server) apiStoredError(w http.ResponseWriter, err error) {
	var pg *pgconn.PgError
	switch {
	case errors.Is(err, ErrEditorialForbidden):
		apiError(w, 403, "forbidden", "Your current role cannot make this change.")
	case errors.Is(err, ErrEditorialConflict):
		apiError(w, 412, "version_conflict", "The publication changed. Fetch it again before retrying.")
	case errors.Is(err, ErrNotFound), errors.As(err, &pg) && pg.Code == "22P02":
		apiError(w, 404, "not_found", "Publication not found.")
	case errors.Is(err, ErrEditorialSlugConflict), errors.As(err, &pg) && pg.Code == "23505":
		apiError(w, 409, "slug_conflict", "That URL slug is already in use.")
	case errors.Is(err, ErrServiceClosed):
		apiError(w, 409, "service_closed", err.Error())
	case errors.Is(err, errAPIAccessConflict):
		apiError(w, 409, "access_conflict", err.Error())
	default:
		server.logger.Printf("editorial API storage error: %v", err)
		apiError(w, 500, "internal_error", "Unable to complete this operation.")
	}
}

func (server *Server) apiPublication(w http.ResponseWriter, r *http.Request, user *User) *Publication {
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		server.apiStoredError(w, err)
		return nil
	}
	if !user.CanViewPublication(publication) {
		apiError(w, 404, "not_found", "Publication not found.")
		return nil
	}
	return publication
}

func (server *Server) apiMe(w http.ResponseWriter, r *http.Request, user *User) {
	principal := r.Context().Value(apiPrincipalKey{}).(*apiPrincipal)
	apiJSON(w, 200, map[string]any{"id": user.PersonID, "name": user.Name, "role": user.EditorialRole(), "scopes": principal.Scopes, "schedule_ownership_required": !user.CanEdit()})
}

func (server *Server) apiIndex(w http.ResponseWriter, r *http.Request) {
	apiJSON(w, 200, map[string]any{"name": "bitcoin++ Insider API", "version": "v1", "openapi": "/api/v1/openapi.json", "authentication": "bitcoin++ scoped bearer token", "token_settings": strings.TrimRight(server.config.BitcoinPlusPlus, "/") + "/dashboard/settings", "publications": "/api/v1/publications", "podcast": "/api/v1/podcast", "stories": "/api/v1/stories", "templates": "/api/v1/templates", "subscription": "/api/v1/me/subscription", "preferences": "/api/v1/me/preferences", "receipts": "/api/v1/me/receipts", "scopes": []string{apiRead, apiWrite, apiReview, apiSchedule, apiAnalytics, apiSubscriberRead, apiSubscriberWrite}})
}

func apiInvalid(w http.ResponseWriter, err error) {
	apiError(w, http.StatusUnprocessableEntity, "validation_failed", err.Error())
}

func apiValidatePublication(publication *Publication) error {
	if publication.Slug != slugify(publication.Slug) {
		return errors.New("slug must contain lowercase letters, numbers and single hyphens")
	}
	if publication.Access == AccessPublic && publication.PublicAt != nil {
		return errors.New("public articles cannot have a later public release time")
	}
	if publication.EmailSendAt != nil && !publication.DeliversTo(DestinationEmail) {
		return errors.New("email_send_at requires the email destination")
	}
	if !publication.DeliversTo(DestinationWeb) {
		return errors.New("destinations must include web")
	}
	if len(publication.Title) > 500 || len(publication.Slug) > 200 || len(publication.Tags) > 100 {
		return errors.New("title, slug or tags exceed their size limits")
	}
	if publication.Media != nil && (safeMediaURL(publication.Media.URL) == "" || publication.Media.Duration < 0) {
		return errors.New("media needs a safe URL and nonnegative duration")
	}
	return publication.Validate()
}

func (server *Server) apiCheckCampaign(ctx context.Context, publication *Publication) error {
	campaign, err := server.store.OpenAccessCampaign(ctx, publication.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if campaign != nil && ((campaign.State == OpenAccessFunding && (publication.Access != AccessMembers || publication.PublicAt != nil)) || (campaign.State == OpenAccessUnlocked && publication.Access != AccessPublic)) {
		return errAPIAccessConflict
	}
	return nil
}
