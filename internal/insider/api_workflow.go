package insider

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"
)

func apiEmptyBody(w http.ResponseWriter, r *http.Request) bool {
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	return apiDecode(w, r, &struct{}{})
}

func (server *Server) apiSubmitReview(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	expected, ok := apiVersion(w, r, p)
	if !ok {
		return
	}
	if !apiEmptyBody(w, r) {
		return
	}
	if p.PendingRevision != nil || (p.Status != StatusDraft && p.Status != StatusReview) {
		apiError(w, 409, "invalid_transition", "Only a draft without a pending revision can be submitted for review.")
		return
	}
	p.Status = StatusReview
	if err := server.store.SaveEditorial(r.Context(), p, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	server.wakeXArticleStaging()
	server.apiPublicationJSON(w, 200, p, user)
}

func (server *Server) apiSuggestRevision(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	expected, ok := apiVersion(w, r, p)
	if !ok {
		return
	}
	if p.PendingRevision != nil {
		apiError(w, 409, "revision_pending", "This post already has a pending revision. Review it before proposing another.")
		return
	}
	var request struct {
		Note    string               `json:"note"`
		Changes *apiPublicationPatch `json:"changes"`
	}
	if !apiDecode(w, r, &request) {
		return
	}
	if request.Changes == nil {
		apiInvalid(w, errors.New("changes must be a JSON object"))
		return
	}
	if len(request.Note) > 10000 {
		apiInvalid(w, errors.New("review notes must be at most 10,000 bytes"))
		return
	}
	patch := request.Changes
	if len(patch.PublishAt) > 0 || len(patch.PublicAt) > 0 || len(patch.EmailSendAt) > 0 {
		apiInvalid(w, errors.New("revisions cannot change publication times; use the scheduling workflow"))
		return
	}
	revision := clonePublication(p)
	if err := patch.apply(revision); err != nil {
		apiInvalid(w, err)
		return
	}
	if p.Status == StatusPublished && !samePublishedDistribution(p, revision) {
		apiError(w, 409, "distribution_locked", "Published distribution settings are locked.")
		return
	}
	if err := apiValidatePublication(revision); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := server.apiCheckCampaign(r.Context(), revision); err != nil {
		server.apiStoredError(w, err)
		return
	}
	revision.Status = StatusReview
	revision.PendingRevision = nil
	revision.RevisionAuthor = ""
	revision.ReviewNote = strings.TrimSpace(request.Note)
	p.PendingRevision, p.RevisionAuthor, p.RevisionAuthorID = revision, user.Name, user.PersonID
	if err := server.store.SaveEditorial(r.Context(), p, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	server.apiPublicationJSON(w, 201, p, user)
}

func (server *Server) apiReviewRevision(w http.ResponseWriter, r *http.Request, user *User) {
	action := r.PathValue("action")
	if action != "approve" && action != "discard" {
		apiError(w, 404, "not_found", "Unknown revision action.")
		return
	}
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	if !user.CanEditPublication(p) {
		apiError(w, 403, "approval_required", "Only the original author or an editor can approve or discard revisions.")
		return
	}
	expected, ok := apiVersion(w, r, p)
	if !ok {
		return
	}
	if !apiEmptyBody(w, r) {
		return
	}
	if p.PendingRevision == nil {
		apiError(w, 409, "no_pending_revision", "There is no pending revision.")
		return
	}
	if action == "approve" {
		revision := publicationForEditing(p)
		if p.Status == StatusPublished && !samePublishedDistribution(p, revision) {
			apiError(w, 409, "distribution_locked", "Published distribution settings are locked.")
			return
		}
		revision.Status = p.Status
		if err := apiValidatePublication(revision); err != nil {
			apiInvalid(w, err)
			return
		}
		if revision.Status == StatusPublished || revision.Status == StatusScheduled {
			if err := revision.ValidatePublicationPolicy(); err != nil {
				apiInvalid(w, err)
				return
			}
		}
		if err := server.apiCheckCampaign(r.Context(), revision); err != nil {
			server.apiStoredError(w, err)
			return
		}
		p = revision
	}
	p.PendingRevision, p.RevisionAuthor, p.ReviewNote, p.RevisionAuthorID = nil, "", "", ""
	if err := server.store.SaveEditorial(r.Context(), p, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	server.wakeXArticleStaging()
	server.apiPublicationJSON(w, 200, p, user)
}

type apiReadinessIssue struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (server *Server) apiScheduleIssues(ctx context.Context, p *Publication, user *User) ([]apiReadinessIssue, error) {
	issues := []apiReadinessIssue{}
	add := func(code, message string) { issues = append(issues, apiReadinessIssue{code, message}) }
	if !user.CanSchedule(p) {
		add("ownership_required", "Only the owning reporter or an editor can schedule this post.")
	}
	if p.Status == StatusPublished {
		add("already_published", "This post is already published.")
	}
	if p.PendingRevision != nil {
		add("revision_pending", "Approve or discard pending changes before scheduling.")
	}
	candidate := clonePublication(p)
	candidate.Status = StatusScheduled
	if err := apiValidatePublication(candidate); err != nil {
		add("validation_failed", err.Error())
	}
	if p.PublishAt == nil || !p.PublishAt.After(time.Now()) {
		add("future_time_required", "Set publish_at to a future RFC 3339 timestamp.")
	}
	if err := p.ValidatePublicationPolicy(); err != nil {
		add("publication_policy", err.Error())
	}
	if p.PublishAt != nil && p.EmailSendAt != nil && p.EmailSendAt.Before(*p.PublishAt) {
		add("email_before_publication", "Email delivery cannot precede web publication.")
	}
	closure, err := server.store.ServiceClosure(ctx)
	if err != nil {
		return nil, err
	}
	if closureEffective(closure, time.Now()) {
		add("service_closed", "Publishing is unavailable after service closure.")
	}
	if p.DeliversTo(DestinationNostr) {
		signing, err := server.store.NostrSigning(ctx, p.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if signing == nil || nostrSigningMatches(p, server.config.BaseURL, signing) != nil {
			add("nostr_approval_required", "Save the final content and publish_at, then approve the exact event in Studio before scheduling.")
		}
	}
	return issues, nil
}

func (server *Server) apiReadiness(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	issues, err := server.apiScheduleIssues(r.Context(), p, user)
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	apiJSON(w, 200, map[string]any{"publication_id": p.ID, "version": p.UpdatedAt.UTC().Format(time.RFC3339Nano), "ready_to_schedule": len(issues) == 0, "issues": issues, "studio": "/studio/articles/" + p.ID + "/edit"})
}

func (server *Server) apiSchedulePublication(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	expected, ok := apiVersion(w, r, p)
	if !ok {
		return
	}
	if !user.CanSchedule(p) {
		apiError(w, 403, "ownership_required", "Only the owning reporter or an editor can schedule this post.")
		return
	}
	var request struct {
		PublishAt   json.RawMessage `json:"publish_at"`
		EmailSendAt json.RawMessage `json:"email_send_at"`
	}
	if !apiDecode(w, r, &request) {
		return
	}
	if err := (apiPublicationPatch{PublishAt: request.PublishAt, EmailSendAt: request.EmailSendAt}).apply(p); err != nil {
		apiInvalid(w, err)
		return
	}
	issues, err := server.apiScheduleIssues(r.Context(), p, user)
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	if len(issues) > 0 {
		apiError(w, 409, issues[0].Code, issues[0].Message)
		return
	}
	p.Status = StatusScheduled
	if err := server.store.SaveEditorial(r.Context(), p, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	server.wakeXArticleStaging()
	server.apiPublicationJSON(w, 200, p, user)
}

func (server *Server) apiUnschedulePublication(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	expected, ok := apiVersion(w, r, p)
	if !ok {
		return
	}
	if !apiEmptyBody(w, r) {
		return
	}
	if !user.CanSchedule(p) {
		apiError(w, 403, "ownership_required", "Only the owning reporter or an editor can unschedule this post.")
		return
	}
	if p.Status != StatusScheduled {
		apiError(w, 409, "invalid_transition", "Only scheduled posts can be unscheduled.")
		return
	}
	p.Status = StatusDraft
	// Keep the proposed times, so the user can revise and approve the next schedule.
	if err := server.store.SaveEditorial(r.Context(), p, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	server.wakeXArticleStaging()
	server.apiPublicationJSON(w, 200, p, user)
}

func apiSelectedRevision(w http.ResponseWriter, r *http.Request, p *Publication) *Publication {
	switch r.URL.Query().Get("revision") {
	case "", "current":
		return p
	case "pending":
		if p.PendingRevision == nil {
			apiError(w, 404, "no_pending_revision", "There is no pending revision.")
			return nil
		}
		view := publicationForEditing(p)
		view.PendingRevision = p.PendingRevision
		return view
	default:
		apiError(w, 400, "invalid_revision", "revision must be current or pending.")
		return nil
	}
}

func (server *Server) apiPublicationSource(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	p = apiSelectedRevision(w, r, p)
	if p == nil {
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": p.Slug + ".md"}))
	_, _ = w.Write([]byte(publicationDocument(p, documentCanonicalURL(p, server.config.BaseURL), true, false)))
}

func (server *Server) apiPreviewPublication(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	p = apiSelectedRevision(w, r, p)
	if p == nil {
		return
	}
	apiJSON(w, 200, map[string]any{"publication_id": p.ID, "version": p.UpdatedAt.UTC().Format(time.RFC3339Nano), "html": string(RenderMarkdown(p.Markdown))})
}

func (server *Server) apiDeliveries(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	deliveries, err := server.store.Deliveries(r.Context(), p.ID)
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	items := []map[string]any{}
	for _, d := range deliveries {
		// Payloads and raw provider errors can contain recipient data or tokens.
		items = append(items, map[string]any{"destination": d.Destination, "status": d.Status, "external_id": d.ExternalID, "attempts": d.Attempts, "has_error": d.LastError != "", "available_at": d.AvailableAt, "completed_at": d.CompletedAt})
	}
	apiJSON(w, 200, map[string]any{"publication_id": p.ID, "items": items})
}

func (server *Server) apiPublicationAnalytics(w http.ResponseWriter, r *http.Request, user *User) {
	p := server.apiPublication(w, r, user)
	if p == nil {
		return
	}
	if !user.CanViewReach(p) {
		apiError(w, 403, "forbidden", "Reach is available to this story's authors, assigned contributors and editors.")
		return
	}
	stats, err := server.store.Stats(r.Context(), p.ID)
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	reach, err := server.store.PublicationReach(r.Context(), []string{p.ID})
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	m := reach[p.ID]
	// Read the background worker's persisted aggregates; an API GET never sends
	// mail or contacts a provider, and never returns per-reader activity.
	apiJSON(w, 200, map[string]any{
		"publication_id": p.ID, "retrieved_at": time.Now().UTC(), "source": "persisted_counters",
		"web_views":        stats.WebViews,
		"paywall_previews": m.PreviewViews, "web_counted_since": m.CountedSince,
		"x":           map[string]any{"post_id": m.XPostID, "metrics": m.X, "observed_at": m.XObservedAt, "has_refresh_error": m.XError != ""},
		"nostr_views": nil,
		"email":       map[string]any{"recipients": stats.Recipients, "scheduled": stats.Scheduled, "provider_accepted": stats.Sent, "delivered": stats.Delivered, "bounced": stats.Bounced, "complained": stats.Complained, "estimated_unique_opens": stats.UniqueOpens, "estimated_total_opens": stats.TotalOpens, "campaign_status": stats.CampaignStatus},
	})
}
