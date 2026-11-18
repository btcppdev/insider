package insider

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MarkdownDigest identifies the exact UTF-8 bytes of the canonical Markdown
// body. Front matter and rendered HTML are excluded so metadata/renderer updates do not
// change the article's editorial record.
func MarkdownDigest(markdown string) string {
	digest := sha256.Sum256([]byte(markdown))
	return hex.EncodeToString(digest[:])
}

func (server *Server) articleMarkdown(w http.ResponseWriter, r *http.Request) {
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}

	now := time.Now().UTC()
	user, _ := server.sessions.Current(r)
	source := publication.Markdown
	canRead := user.CanRead(publication, now)
	if !canRead && user != nil && strings.TrimSpace(user.PersonID) != "" {
		canRead, err = server.store.HasPaidAccess(r.Context(), user.PersonID, publication.ID, now)
		if err != nil {
			server.internalError(w, err)
			return
		}
	}
	closure, err := server.store.ServiceClosure(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	if closureEffective(closure, now) && publication.EffectiveAccess(now) != AccessPublic {
		canRead = false
	}
	if !canRead {
		source = MemberPreviewText(publication.Markdown, MemberPreviewPercent)
		if source != "" {
			source += "\n\n[Continue reading on bitcoin++ Insider](" + strings.TrimRight(server.config.BaseURL, "/") + "/p/" + url.PathEscape(publication.Slug) + ")"
		}
	}
	document := clonePublication(publication)
	document.Markdown = source
	source = publicationDocument(document, documentCanonicalURL(publication, server.config.BaseURL), false, !canRead)

	servedDigest := sha256.Sum256([]byte(source))
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `inline; filename="`+url.PathEscape(publication.Slug)+`.md"`)
	w.Header().Set("Content-Digest", "sha-256=:"+base64.StdEncoding.EncodeToString(servedDigest[:])+":")
	w.Header().Set("X-Canonical-Markdown-SHA256", MarkdownDigest(publication.Markdown))
	w.Header().Set("X-Robots-Tag", "noindex")
	if publication.EffectiveAccess(now) != AccessPublic {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Vary", "Cookie")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	_, _ = w.Write([]byte(source))
}
