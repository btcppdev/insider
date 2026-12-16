package insider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

type apiAuthor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type apiMedia struct {
	URL             string `json:"url"`
	MIMEType        string `json:"mime_type"`
	Bytes           int64  `json:"bytes"`
	DurationSeconds int64  `json:"duration_seconds"`
}

type apiPublicationView struct {
	NostrApprovalRequired        bool              `json:"nostr_approval_required"`
	ID                           string            `json:"id"`
	Version                      string            `json:"version"`
	Title                        string            `json:"title"`
	Subtitle                     string            `json:"subtitle"`
	Slug                         string            `json:"slug"`
	Kind                         ContentKind       `json:"kind"`
	Status                       PublicationStatus `json:"status"`
	Series                       PublicationSeries `json:"series"`
	Access                       AccessLevel       `json:"access"`
	AccessReason                 string            `json:"access_reason"`
	Markdown                     *string           `json:"markdown,omitempty"`
	Tags                         []string          `json:"tags"`
	CoverURL                     string            `json:"cover_url"`
	CoverAlt                     string            `json:"cover_alt"`
	Authors                      []apiAuthor       `json:"authors"`
	Contributors                 []apiAuthor       `json:"contributors"`
	Media                        *apiMedia         `json:"media"`
	PodcastGUID                  string            `json:"podcast_guid"`
	Podcast                      PodcastEpisode    `json:"podcast"`
	Destinations                 []Destination     `json:"destinations"`
	XFormat                      string            `json:"x_format"`
	XCoverPosition               string            `json:"x_cover_position"`
	EmailStreams                 []string          `json:"email_streams"`
	EmailSubject                 string            `json:"email_subject"`
	EmailPreview                 string            `json:"email_preview"`
	PublishAt                    *time.Time        `json:"publish_at"`
	EmailSendAt                  *time.Time        `json:"email_send_at"`
	PublicAt                     *time.Time        `json:"public_at"`
	PublishedAt                  *time.Time        `json:"published_at"`
	CreatedAt                    time.Time         `json:"created_at"`
	UpdatedAt                    time.Time         `json:"updated_at"`
	PermanentPaywallAcknowledged bool              `json:"permanent_paywall_acknowledged"`
	HasPendingRevision           bool              `json:"has_pending_revision"`
	PendingRevision              *apiRevisionView  `json:"pending_revision,omitempty"`
	Permissions                  map[string]bool   `json:"permissions"`
	Links                        map[string]string `json:"links"`
}

type apiRevisionView struct {
	Author  string              `json:"author"`
	Note    string              `json:"note"`
	Content *apiPublicationView `json:"content"`
}

func (server *Server) apiView(publication *Publication, user *User, detail bool) *apiPublicationView {
	view := &apiPublicationView{NostrApprovalRequired: publication.NostrApprovalRequired,
		ID: publication.ID, Version: publication.UpdatedAt.UTC().Format(time.RFC3339Nano),
		Title: publication.Title, Subtitle: publication.Dek, Slug: publication.Slug,
		Kind: publication.Kind, Status: publication.Status, Series: publication.Series,
		Access: publication.Access, AccessReason: publication.AccessReason,
		Tags: append([]string{}, publication.Tags...), CoverURL: publication.CoverURL, CoverAlt: publication.CoverAlt,
		Authors: []apiAuthor{}, Contributors: []apiAuthor{}, PodcastGUID: publication.PodcastGUID, Podcast: publication.Podcast,
		Destinations: append([]Destination{}, publication.Destinations...), EmailStreams: append([]string{}, publication.EmailStreams...),
		EmailSubject: publication.EmailSubject, EmailPreview: publication.EmailPreview, XFormat: publication.XFormat, XCoverPosition: publication.XCoverPosition,
		PublishAt: publication.PublishAt, EmailSendAt: publication.EmailSendAt, PublicAt: publication.PublicAt,
		PublishedAt: publication.PublishedAt, CreatedAt: publication.CreatedAt, UpdatedAt: publication.UpdatedAt,
		PermanentPaywallAcknowledged: publication.PermanentPaywallAcknowledged,
		HasPendingRevision:           publication.PendingRevision != nil,
		Permissions: map[string]bool{
			"edit_draft":       user.CanEditPublication(publication) && (publication.Status == StatusDraft || publication.Status == StatusReview) && publication.PendingRevision == nil,
			"review":           user.CanEditPublication(publication),
			"suggest":          user.CanViewPublication(publication) && publication.Kind != KindDigest,
			"approve_revision": user.CanEditPublication(publication),
			"schedule":         user.CanSchedule(publication) && publication.Status != StatusPublished && publication.PendingRevision == nil,
			"analytics":        user.CanReport(),
		},
		Links: map[string]string{"self": "/api/v1/publications/" + publication.ID, "studio": "/studio/articles/" + publication.ID + "/edit", "source": "/api/v1/publications/" + publication.ID + "/source.md"},
	}
	for _, author := range publication.Authors {
		view.Authors = append(view.Authors, apiAuthor{author.PersonID, author.Name})
	}
	for _, author := range publication.Contributors {
		view.Contributors = append(view.Contributors, apiAuthor{author.PersonID, author.Name})
	}
	if publication.Media != nil {
		view.Media = &apiMedia{publication.Media.URL, publication.Media.MIMEType, publication.Media.Bytes, int64(publication.Media.Duration / time.Second)}
	}
	if detail {
		body := publication.Markdown
		view.Markdown = &body
		if publication.PendingRevision != nil {
			revision := publicationForEditing(publication)
			revision.PendingRevision = nil
			view.PendingRevision = &apiRevisionView{publication.RevisionAuthor, revision.ReviewNote, server.apiView(revision, user, false)}
			view.PendingRevision.Content.Markdown = &revision.Markdown
		}
	}
	return view
}

func (server *Server) apiPublicationJSON(w http.ResponseWriter, status int, publication *Publication, user *User) {
	w.Header().Set("ETag", `"`+publication.UpdatedAt.UTC().Format(time.RFC3339Nano)+`"`)
	apiJSON(w, status, server.apiView(publication, user, true))
}

func (server *Server) apiGetPublication(w http.ResponseWriter, r *http.Request, user *User) {
	if publication := server.apiPublication(w, r, user); publication != nil {
		server.apiPublicationJSON(w, 200, publication, user)
	}
}

func (server *Server) apiListPublications(w http.ResponseWriter, r *http.Request, user *User) {
	query := r.URL.Query()
	for key := range query {
		switch key {
		case "status", "kind", "series", "author_id", "q", "slug", "updated_since", "limit", "cursor":
		default:
			apiError(w, 400, "invalid_filter", "Unknown publication filter: "+key)
			return
		}
	}
	limit := 50
	if value := query.Get("limit"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 100 {
			apiError(w, 400, "invalid_filter", "limit must be between 1 and 100.")
			return
		}
		limit = parsed
	}
	statuses := map[PublicationStatus]bool{}
	if value := query.Get("status"); value != "" {
		for _, status := range strings.Split(value, ",") {
			switch PublicationStatus(status) {
			case StatusDraft, StatusReview, StatusScheduled, StatusPublished:
				statuses[PublicationStatus(status)] = true
			default:
				apiError(w, 400, "invalid_filter", "Unknown publication status.")
				return
			}
		}
	}
	if kind := ContentKind(query.Get("kind")); kind != "" && kind != KindArticle && kind != KindPost && kind != KindPodcast && kind != KindVideo && kind != KindDigest {
		apiError(w, 400, "invalid_filter", "Unknown content kind.")
		return
	}
	if series := PublicationSeries(query.Get("series")); series != "" && !series.Valid() {
		apiError(w, 400, "invalid_filter", "Unknown publication series.")
		return
	}
	var since, cursorTime time.Time
	var cursorID string
	if value := query.Get("updated_since"); value != "" {
		var err error
		since, err = time.Parse(time.RFC3339Nano, value)
		if err != nil {
			apiError(w, 400, "invalid_filter", "updated_since must be an RFC 3339 timestamp.")
			return
		}
	}
	if value := query.Get("cursor"); value != "" {
		raw, err := base64.RawURLEncoding.DecodeString(value)
		parts := strings.SplitN(string(raw), "\n", 2)
		if err != nil || len(parts) != 2 || len(parts[1]) > 64 || parts[1] == "" {
			apiError(w, 400, "invalid_cursor", "Invalid pagination cursor.")
			return
		}
		cursorTime, err = time.Parse(time.RFC3339Nano, parts[0])
		if err != nil {
			apiError(w, 400, "invalid_cursor", "Invalid pagination cursor.")
			return
		}
		cursorID = parts[1]
	}
	publications, err := server.store.List(r.Context(), true)
	if err != nil {
		server.apiStoredError(w, err)
		return
	}
	sort.Slice(publications, func(i, j int) bool {
		if publications[i].CreatedAt.Equal(publications[j].CreatedAt) {
			return publications[i].ID > publications[j].ID
		}
		return publications[i].CreatedAt.After(publications[j].CreatedAt)
	})
	authorID := query.Get("author_id")
	if authorID == "me" {
		authorID = user.PersonID
	}
	term := strings.ToLower(query.Get("q"))
	if len(term) > 500 {
		apiError(w, 400, "invalid_filter", "q must be at most 500 bytes.")
		return
	}
	selected := []*Publication{}
	for _, p := range publications {
		if !user.CanViewPublication(p) || (len(statuses) > 0 && !statuses[p.Status]) || (query.Get("kind") != "" && query.Get("kind") != string(p.Kind)) || (query.Get("series") != "" && query.Get("series") != string(p.Series)) || (query.Get("slug") != "" && query.Get("slug") != p.Slug) || (!since.IsZero() && p.UpdatedAt.Before(since)) {
			continue
		}
		if term != "" && !strings.Contains(strings.ToLower(p.Title+"\n"+p.Dek+"\n"+strings.Join(p.Tags, " ")), term) {
			continue
		}
		if authorID != "" && !(&User{Author: Author{PersonID: authorID}}).OwnsPublication(p) {
			continue
		}
		if cursorID != "" && (p.CreatedAt.After(cursorTime) || (p.CreatedAt.Equal(cursorTime) && p.ID >= cursorID)) {
			continue
		}
		selected = append(selected, p)
		if len(selected) > limit {
			break
		}
	}
	var next string
	if len(selected) > limit {
		selected = selected[:limit]
		last := selected[len(selected)-1]
		query.Set("cursor", base64.RawURLEncoding.EncodeToString([]byte(last.CreatedAt.UTC().Format(time.RFC3339Nano)+"\n"+last.ID)))
		next = "/api/v1/publications?" + query.Encode()
	}
	items := make([]*apiPublicationView, 0, len(selected))
	for _, p := range selected {
		items = append(items, server.apiView(p, user, false))
	}
	apiJSON(w, 200, map[string]any{"items": items, "next": next})
}

type apiPublicationPatch struct {
	Title                        *string            `json:"title"`
	Subtitle                     *string            `json:"subtitle"`
	Slug                         *string            `json:"slug"`
	Kind                         *ContentKind       `json:"kind"`
	Series                       *PublicationSeries `json:"series"`
	Access                       *AccessLevel       `json:"access"`
	AccessReason                 *string            `json:"access_reason"`
	Markdown                     *string            `json:"markdown"`
	CoverURL                     *string            `json:"cover_url"`
	CoverAlt                     *string            `json:"cover_alt"`
	Tags                         *[]string          `json:"tags"`
	Media                        json.RawMessage    `json:"media"`
	PodcastGUID                  *string            `json:"podcast_guid"`
	Podcast                      *PodcastEpisode    `json:"podcast"`
	Destinations                 *[]Destination     `json:"destinations"`
	XFormat                      *string            `json:"x_format"`
	XCoverPosition               *string            `json:"x_cover_position"`
	EmailStreams                 *[]string          `json:"email_streams"`
	EmailSubject                 *string            `json:"email_subject"`
	EmailPreview                 *string            `json:"email_preview"`
	PublishAt                    json.RawMessage    `json:"publish_at"`
	EmailSendAt                  json.RawMessage    `json:"email_send_at"`
	PublicAt                     json.RawMessage    `json:"public_at"`
	PermanentPaywallAcknowledged *bool              `json:"permanent_paywall_acknowledged"`
}

func (patch *apiPublicationPatch) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("changes must be a JSON object")
	}
	for name, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) && name != "media" && name != "publish_at" && name != "email_send_at" && name != "public_at" {
			return errors.New(name + " cannot be null")
		}
	}
	// The alias avoids invoking this method again while preserving strict fields.
	type plainPatch apiPublicationPatch
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*plainPatch)(patch))
}

func (patch apiPublicationPatch) apply(publication *Publication) error {
	if patch.Podcast != nil {
		publication.Podcast = *patch.Podcast
	}
	for _, pair := range []struct {
		value  *string
		target *string
	}{
		{patch.Title, &publication.Title}, {patch.Subtitle, &publication.Dek}, {patch.Slug, &publication.Slug},
		{patch.AccessReason, &publication.AccessReason}, {patch.CoverURL, &publication.CoverURL},
		{patch.CoverAlt, &publication.CoverAlt}, {patch.PodcastGUID, &publication.PodcastGUID},
		{patch.EmailSubject, &publication.EmailSubject}, {patch.EmailPreview, &publication.EmailPreview},
		{patch.XFormat, &publication.XFormat},
		{patch.XCoverPosition, &publication.XCoverPosition},
	} {
		if pair.value != nil {
			*pair.target = strings.TrimSpace(*pair.value)
		}
	}
	if patch.Markdown != nil {
		publication.Markdown = *patch.Markdown
	}
	if patch.Kind != nil {
		publication.Kind = *patch.Kind
	}
	if patch.Series != nil {
		publication.Series = *patch.Series
	}
	if patch.Access != nil {
		publication.Access = *patch.Access
	}
	if patch.Tags != nil {
		publication.Tags = append([]string{}, (*patch.Tags)...)
	}
	if patch.Destinations != nil {
		publication.Destinations = append([]Destination{}, (*patch.Destinations)...)
	}
	if patch.EmailStreams != nil {
		publication.EmailStreams = append([]string{}, (*patch.EmailStreams)...)
	}
	if patch.PermanentPaywallAcknowledged != nil {
		publication.PermanentPaywallAcknowledged = *patch.PermanentPaywallAcknowledged
	}
	for _, field := range []struct {
		raw    json.RawMessage
		target **time.Time
	}{
		{patch.PublishAt, &publication.PublishAt}, {patch.EmailSendAt, &publication.EmailSendAt}, {patch.PublicAt, &publication.PublicAt},
	} {
		if len(field.raw) == 0 {
			continue
		}
		if string(field.raw) == "null" {
			*field.target = nil
			continue
		}
		var stamp time.Time
		if json.Unmarshal(field.raw, &stamp) != nil || stamp.IsZero() {
			return errors.New("dates must be RFC 3339 timestamps with an explicit timezone, or null")
		}
		stamp = stamp.UTC()
		*field.target = &stamp
	}
	if len(patch.Media) > 0 {
		if string(patch.Media) == "null" {
			publication.Media = nil
		} else {
			var media apiMedia
			decoder := json.NewDecoder(bytes.NewReader(patch.Media))
			decoder.DisallowUnknownFields()
			if decoder.Decode(&media) != nil || media.Bytes < 0 || media.DurationSeconds < 0 || media.DurationSeconds > 7*24*60*60 {
				return errors.New("invalid media metadata")
			}
			publication.Media = &Media{URL: media.URL, MIMEType: media.MIMEType, Bytes: media.Bytes, Duration: time.Duration(media.DurationSeconds) * time.Second}
		}
	}
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	return nil
}

func (server *Server) apiCreatePublication(w http.ResponseWriter, r *http.Request, user *User) {
	var patch apiPublicationPatch
	if !apiDecode(w, r, &patch) {
		return
	}
	publication := &Publication{Kind: KindArticle, Status: StatusDraft, Access: AccessPublic, Series: SeriesArticles, Authors: []Author{user.Author}, Destinations: []Destination{DestinationWeb}}
	if err := patch.apply(publication); err != nil {
		apiInvalid(w, err)
		return
	}
	if publication.Slug == "" {
		publication.Slug = slugify(publication.Title)
	}
	if err := apiValidatePublication(publication); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := server.store.SaveEditorial(r.Context(), publication, user, time.Time{}); err != nil {
		server.apiStoredError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/publications/"+url.PathEscape(publication.ID))
	server.apiPublicationJSON(w, 201, publication, user)
}

func (server *Server) apiUpdatePublication(w http.ResponseWriter, r *http.Request, user *User) {
	publication := server.apiPublication(w, r, user)
	if publication == nil {
		return
	}
	if !user.CanEditPublication(publication) {
		apiError(w, 403, "suggestion_required", "Submit your changes to /api/v1/publications/"+publication.ID+"/reviews for approval by the original author or an editor.")
		return
	}
	expected, ok := apiVersion(w, r, publication)
	if !ok {
		return
	}
	if publication.Status != StatusDraft && publication.Status != StatusReview {
		apiError(w, 409, "revision_required", "Suggest a revision for a scheduled or published post.")
		return
	}
	if publication.PendingRevision != nil {
		apiError(w, 409, "revision_pending", "Approve or discard the pending revision before editing.")
		return
	}
	var patch apiPublicationPatch
	if !apiDecode(w, r, &patch) {
		return
	}
	if !user.CanSchedule(publication) && (len(patch.PublishAt) > 0 || len(patch.PublicAt) > 0 || len(patch.EmailSendAt) > 0) {
		apiError(w, 403, "forbidden", "Only the owning reporter or an editor can change publication times.")
		return
	}
	if err := patch.apply(publication); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := apiValidatePublication(publication); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := server.apiCheckCampaign(r.Context(), publication); err != nil {
		server.apiStoredError(w, err)
		return
	}
	if err := server.store.SaveEditorial(r.Context(), publication, user, expected); err != nil {
		server.apiStoredError(w, err)
		return
	}
	server.apiPublicationJSON(w, 200, publication, user)
}

// Published distribution snapshots cannot be changed through proposals either.
func samePublishedDistribution(a, b *Publication) bool {
	return slices.Equal(a.Destinations, b.Destinations) && slices.Equal(a.EmailStreams, b.EmailStreams) &&
		a.EmailSubject == b.EmailSubject && a.EmailPreview == b.EmailPreview && a.XFormat == b.XFormat &&
		equalOptionalTime(a.PublishAt, b.PublishAt) && equalOptionalTime(a.EmailSendAt, b.EmailSendAt)
}
