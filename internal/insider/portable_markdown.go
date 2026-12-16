package insider

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// publicationDocument puts portable metadata in YAML front matter and preserves
// the body byte for byte. JSON-encoded values are also valid YAML flow values;
// quoting every string keeps dates, colons, newlines and delimiters unambiguous.
// Editorial settings are included only in authenticated Studio exports.
func publicationDocument(p *Publication, canonicalURL string, editorial, preview bool) string {
	var document strings.Builder
	document.WriteString("---\n")
	field := func(key string, value any) {
		encoded, _ := json.Marshal(value) // All values below are JSON-safe scalars, slices or maps.
		document.WriteString(key + ": " + string(encoded) + "\n")
	}
	optional := func(key, value string) {
		if value != "" {
			field(key, value)
		}
	}
	date := func(key string, value *time.Time) {
		if value != nil && !value.IsZero() {
			field(key, value.UTC().Format(time.RFC3339Nano))
		}
	}
	field("title", p.Title)
	field("subtitle", p.Dek)
	field("slug", p.Slug)
	field("type", p.Kind)
	field("status", p.Status)
	field("series", p.Series)
	tags := append([]string{}, p.Tags...)
	field("tags", tags)
	field("authors", documentAuthors(p.Authors))
	optional("cover_image", p.CoverURL)
	optional("cover_alt", p.CoverAlt)
	field("access", p.Access)
	optional("access_reason", p.AccessReason)
	optional("id", p.ID)
	optional("canonical_url", canonicalURL)
	date("created_at", &p.CreatedAt)
	date("updated_at", &p.UpdatedAt)
	date("published_at", p.PublishedAt)
	date("public_at", p.PublicAt)
	if p.Media != nil && !preview {
		field("media", map[string]any{"url": p.Media.URL, "mime_type": p.Media.MIMEType, "bytes": p.Media.Bytes, "duration": p.Media.Duration.String()})
	}
	optional("podcast_guid", p.PodcastGUID)
	if p.Kind == KindPodcast {
		field("podcast", p.Podcast)
	}
	if editorial {
		date("publish_at", p.PublishAt)
		date("email_send_at", p.EmailSendAt)
		field("destinations", append([]Destination{}, p.Destinations...))
		field("x_format", p.XFormat)
		field("x_cover_position", p.XCoverPosition)
		field("email_streams", append([]string{}, p.EmailStreams...))
		field("email_subject", p.EmailSubject)
		field("email_preview", p.EmailPreview)
		field("contributors", documentAuthors(p.Contributors))
		field("revision_pending", p.PendingRevision != nil)
		field("permanent_paywall_acknowledged", p.PermanentPaywallAcknowledged)
	}
	if preview {
		field("preview", true)
	}
	field("body_sha256", MarkdownDigest(p.Markdown))
	document.WriteString("---\n\n")
	document.WriteString(p.Markdown)
	return document.String()
}

func documentCanonicalURL(p *Publication, baseURL string) string {
	if p == nil || p.Status != StatusPublished || p.Slug == "" || p.Kind == KindDigest {
		return ""
	}
	return strings.TrimRight(baseURL, "/") + "/p/" + url.PathEscape(p.Slug)
}

// Internal account IDs and revision authors are intentionally not portable
// byline data. Profile URLs retain a public link to the author's identity.
func documentAuthors(authors []Author) []map[string]string {
	result := make([]map[string]string, 0, len(authors))
	for _, author := range authors {
		person := map[string]string{"name": author.Name}
		if author.ProfileURL != "" {
			person["url"] = author.ProfileURL
		}
		if author.PhotoURL != "" {
			person["image"] = author.PhotoURL
		}
		result = append(result, person)
	}
	return result
}

func (server *Server) editorMarkdown(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSONError(w, "Could not read the draft (maximum 1 MiB).", status)
		return
	}
	if !server.validCSRF(r) {
		writeJSONError(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	var existing *Publication
	var pendingRevision *Publication
	var canonicalURL string
	if id := r.PathValue("id"); id != "" {
		var err error
		existing, err = server.store.GetByID(r.Context(), id)
		if err != nil || !user.CanViewPublication(existing) {
			writeJSONError(w, "Post not found.", http.StatusNotFound)
			return
		}
		expected, err := time.Parse(time.RFC3339Nano, r.FormValue("version"))
		if err != nil || !expected.Equal(existing.UpdatedAt) {
			writeJSONError(w, "This post has changed since you opened it. Copy your unsaved writing before reloading to export the latest metadata.", http.StatusConflict)
			return
		}
		pendingRevision = existing.PendingRevision
		canonicalURL = documentCanonicalURL(existing, server.config.BaseURL)
		existing = publicationForEditing(existing)
	} else if !user.CanReport() {
		writeJSONError(w, "An assigned post is required.", http.StatusForbidden)
		return
	}
	p, err := server.publicationFieldsFromForm(r, existing, user)
	if err != nil {
		writeJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Exporting never changes workflow state, and includes the exact unsaved body.
	p.Markdown = r.FormValue("markdown")
	p.PendingRevision = pendingRevision
	if existing != nil {
		p.Status = existing.Status
		// Controls can be absent for a pending revision or a restricted role.
		if !r.PostForm.Has("publish_at") {
			p.PublishAt = existing.PublishAt
		}
		if !r.PostForm.Has("public_at") {
			p.PublicAt = existing.PublicAt
		}
		if !r.PostForm.Has("email_send_at") {
			p.EmailSendAt = existing.EmailSendAt
		}
	}
	if err := server.applyContributorAssignments(r, p, user); err != nil {
		writeJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	filename := p.Slug
	if filename == "" {
		filename = "untitled"
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"markdown": publicationDocument(p, canonicalURL, true, false), "filename": filename + ".md"})
}
