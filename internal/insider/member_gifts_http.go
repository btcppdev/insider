package insider

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Explicitly creating/copying a link is free. Only a recipient's authenticated
// claim consumes a read; GETs and social/email link previews never do.
func (s *Server) createMemberGiftLink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.rejectClosedPurchase(w, r) {
		return
	}
	if len(s.config.TrackingSecret) == 0 {
		http.Error(w, "Sharing is not configured.", http.StatusServiceUnavailable)
		return
	}
	user, _ := s.sessions.Current(r)
	if user == nil || user.PersonID == "" {
		http.Error(w, "Sign in again to share this article.", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if !s.validCSRF(r) {
		http.Error(w, "Refresh the page and try again.", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	p, err := s.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || p.Status != StatusPublished || p.EffectiveAccess(now) != AccessMembers {
		http.NotFound(w, r)
		return
	}
	a, err := s.store.MemberGiftAllowance(r.Context(), user.PersonID, now)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if !a.Eligible || a.Remaining == 0 {
		http.Error(w, "No included gift reads are available. Visit your account to see your allowance.", http.StatusConflict)
		return
	}
	link, err := s.store.EnsureGiftLink(r.Context(), p.ID, user.PersonID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"url": s.giftURL(link)})
		return
	}
	http.Redirect(w, r, "/p/"+url.PathEscape(p.Slug)+"/share", http.StatusSeeOther)
}
