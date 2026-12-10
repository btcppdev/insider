package insider

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (s *Server) podcastSettings(w http.ResponseWriter, r *http.Request) {
	u := s.requireReporter(w, r)
	if u == nil {
		return
	}
	probe := r.Method == http.MethodPost
	if probe {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	}
	if probe && !s.validCSRF(r) {
		http.Error(w, "Invalid CSRF token.", 400)
		return
	}
	d, err := s.podcastDesk(r.Context(), probe)
	if err != nil {
		s.internalError(w, err)
		return
	}
	s.render(w, r, "podcast_settings.tmpl", pageData{Title: "Podcasts", User: u, PodcastDesk: d, Notice: r.URL.Query().Get("notice")})
}

func (s *Server) savePodcastSettings(w http.ResponseWriter, r *http.Request) {
	u := s.requireEditor(w, r)
	if u == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if !s.validCSRF(r) {
		http.Error(w, "Invalid CSRF token.", 400)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid show settings.", 400)
		return
	}
	version, err := strconv.ParseInt(r.PostForm.Get("version"), 10, 64)
	if err != nil || version < 0 {
		http.Error(w, "Reload the show settings before saving.", 400)
		return
	}
	f := func(key string) string { return strings.TrimSpace(r.PostForm.Get(key)) }
	show := PodcastShow{Title: f("title"), Description: f("description"), Author: f("author"), OwnerName: f("owner_name"), OwnerEmail: f("owner_email"), Language: f("language"), Category: f("category"), ArtworkURL: f("artwork_url"), Type: f("type"), Explicit: f("explicit") == "1", AppleURL: f("apple_url"), SpotifyURL: f("spotify_url")}
	if show.ArtworkURL == strings.TrimRight(s.config.BaseURL, "/")+"/podcast/artwork.jpg" {
		show.ArtworkURL = ""
	}
	if err = show.Validate(); err != nil {
		s.podcastSettingsError(w, r, u, show, version, err.Error(), 400)
		return
	}
	if err = s.store.SavePodcastShow(r.Context(), &show, u, version); err != nil {
		if errors.Is(err, ErrEditorialConflict) {
			s.podcastSettingsError(w, r, u, show, version, "These settings changed. Reload the page before saving.", 409)
			return
		}
		s.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/podcasts?notice="+url.QueryEscape("Show settings saved."), 303)
}

func (s *Server) podcastSettingsError(w http.ResponseWriter, r *http.Request, u *User, show PodcastShow, version int64, message string, status int) {
	d, err := s.podcastDesk(r.Context(), false)
	if err != nil {
		s.internalError(w, err)
		return
	}
	show.Version = version
	d.Show = show
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	s.render(w, r, "podcast_settings.tmpl", pageData{Title: "Podcasts", User: u, PodcastDesk: d, FormError: message})
}

func (s *Server) apiPodcast(w http.ResponseWriter, r *http.Request, u *User) {
	if r.Method == http.MethodPatch {
		if !u.CanEdit() {
			apiError(w, 403, "editor_required", "Only editors can change podcast show settings.")
			return
		}
		var request struct {
			Version *int64      `json:"version"`
			Show    PodcastShow `json:"show"`
		}
		if !apiDecode(w, r, &request) {
			return
		}
		if request.Version == nil || *request.Version < 0 {
			apiError(w, 400, "version_required", "Provide the current show version.")
			return
		}
		show := request.Show
		if show.ArtworkURL == strings.TrimRight(s.config.BaseURL, "/")+"/podcast/artwork.jpg" {
			show.ArtworkURL = ""
		}
		if err := show.Validate(); err != nil {
			apiInvalid(w, err)
			return
		}
		if err := s.store.SavePodcastShow(r.Context(), &show, u, *request.Version); err != nil {
			if errors.Is(err, ErrEditorialConflict) {
				apiError(w, 409, "version_conflict", "The podcast show changed. Fetch it again before saving.")
				return
			}
			s.apiStoredError(w, err)
			return
		}
	}
	d, err := s.podcastDesk(r.Context(), r.Method == http.MethodPost)
	if err != nil {
		s.apiStoredError(w, err)
		return
	}
	apiJSON(w, 200, d)
}
