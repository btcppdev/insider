package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/language"
)

// One show owns the existing, stable /podcast/feed.xml URL.
type PodcastShow struct {
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Author      string    `json:"author"`
	OwnerName   string    `json:"owner_name"`
	OwnerEmail  string    `json:"owner_email"`
	Language    string    `json:"language"`
	Category    string    `json:"category"`
	ArtworkURL  string    `json:"artwork_url"`
	Type        string    `json:"type"`
	Explicit    bool      `json:"explicit"`
	AppleURL    string    `json:"apple_url"`
	SpotifyURL  string    `json:"spotify_url"`
	Version     int64     `json:"version"`
	UpdatedBy   string    `json:"updated_by,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
}

type PodcastEpisode struct {
	Type     string `json:"type"`
	Episode  int    `json:"episode"`
	Season   int    `json:"season"`
	Explicit bool   `json:"explicit"`
}

var podcastCategories = []string{"Arts", "Business", "Comedy", "Education", "Fiction", "Government", "History", "Health & Fitness", "Kids & Family", "Leisure", "Music", "News", "Religion & Spirituality", "Science", "Society & Culture", "Sports", "Technology", "True Crime", "TV & Film"}

func defaultPodcastShow() PodcastShow {
	return PodcastShow{Title: "bitcoin++ Insider Edition", Description: "Reporting and conversations from the Bitcoin developer ecosystem.", Author: "bitcoin++", OwnerName: "bitcoin++", OwnerEmail: "insider@btcpp.dev", Language: "en-us", Category: "Technology", Type: "episodic"}
}

func (s PodcastShow) Validate() error {
	for _, f := range []struct {
		name, value string
		limit       int
	}{{"Show title", s.Title, 200}, {"Description", s.Description, 4000}, {"Author", s.Author, 200}, {"Contact name", s.OwnerName, 200}} {
		if strings.TrimSpace(f.value) == "" || len(f.value) > f.limit {
			return fmt.Errorf("%s is required and must be at most %d characters", f.name, f.limit)
		}
	}
	if s.OwnerEmail != "" {
		a, err := mail.ParseAddress(s.OwnerEmail)
		if err != nil || a.Address != s.OwnerEmail || len(s.OwnerEmail) > 254 {
			return errors.New("enter a valid contact email address")
		}
	}
	if _, err := language.Parse(s.Language); err != nil || s.Language == "" || len(s.Language) > 35 {
		return errors.New("enter a valid language code, such as en-us")
	}
	validCategory := false
	for _, c := range podcastCategories {
		validCategory = validCategory || s.Category == c
	}
	if !validCategory {
		return errors.New("choose a podcast category")
	}
	if s.Type != "episodic" && s.Type != "serial" {
		return errors.New("show type must be episodic or serial")
	}
	if s.ArtworkURL != "" && !publicPodcastURL(s.ArtworkURL) {
		return errors.New("artwork must have a public HTTPS URL")
	}
	for _, listing := range []struct{ value, host, path string }{{s.AppleURL, "podcasts.apple.com", "/"}, {s.SpotifyURL, "open.spotify.com", "/show/"}} {
		if listing.value == "" {
			continue
		}
		u, err := url.Parse(listing.value)
		if err != nil || u.Scheme != "https" || u.Host != listing.host || u.User != nil || !strings.HasPrefix(u.Path, listing.path) {
			return errors.New("use an Apple Podcasts show URL or a Spotify /show/ URL")
		}
	}
	return nil
}

func publicPodcastURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !publicSocialIP(ip) {
		return false
	}
	if u.Hostname() == "localhost" || strings.HasSuffix(u.Hostname(), ".localhost") || strings.HasSuffix(u.Hostname(), ".local") {
		return false
	}
	return err == nil && len(raw) <= 4000 && u.Scheme == "https" && u.Host != "" && u.User == nil && u.Fragment == "" && validSocialImageURL(u)
}

func (p *Publication) podcastMediaError() error {
	if p.Media == nil || safeMediaURL(p.Media.URL) == "" || p.Media.Bytes <= 0 {
		return errors.New("attach episode audio before scheduling or publishing")
	}
	switch strings.ToLower(p.Media.MIMEType) {
	case "audio/mpeg", "audio/mp4", "audio/x-m4a":
	default:
		return errors.New("podcast audio must be MP3 or M4A (audio/mpeg or audio/mp4)")
	}
	if p.Media.Duration < 0 {
		return errors.New("episode duration cannot be negative")
	}
	return nil
}

func podcastGUID(p *Publication) string {
	if guid := strings.TrimSpace(p.PodcastGUID); guid != "" {
		return guid
	}
	return "btcpp-insider:" + p.ID
}

func (server *Server) podcastShow(ctx context.Context) (PodcastShow, error) {
	show, err := server.store.PodcastShow(ctx)
	if show.ArtworkURL == "" {
		show.ArtworkURL = strings.TrimRight(server.config.BaseURL, "/") + "/podcast/artwork.jpg"
		if server.config.PodcastArtwork != "" {
			show.ArtworkURL = server.config.PodcastArtwork
		}
	}
	return show, err
}

func (s *MemoryStore) PodcastShow(context.Context) (PodcastShow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.podcastShow == nil {
		return defaultPodcastShow(), nil
	}
	return *s.podcastShow, nil
}
func (s *MemoryStore) SavePodcastShow(_ context.Context, next *PodcastShow, user *User, expected int64) error {
	if user == nil || !user.CanEdit() {
		return ErrEditorialForbidden
	}
	if err := next.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := int64(0)
	if s.podcastShow != nil {
		current = s.podcastShow.Version
	}
	if current != expected {
		return ErrEditorialConflict
	}
	next.Version = current + 1
	next.UpdatedBy = user.PersonID
	next.UpdatedAt = time.Now().UTC()
	copy := *next
	s.podcastShow = &copy
	return nil
}
func (s *PostgresStore) PodcastShow(ctx context.Context) (PodcastShow, error) {
	show := defaultPodcastShow()
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT settings FROM insider_podcast_show WHERE singleton=true`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return show, nil
	}
	if err != nil {
		return show, err
	}
	err = json.Unmarshal(raw, &show)
	return show, err
}
func (s *PostgresStore) SavePodcastShow(ctx context.Context, next *PodcastShow, user *User, expected int64) error {
	if user == nil || !user.CanEdit() {
		return ErrEditorialForbidden
	}
	if err := next.Validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-podcast-show',0))`); err != nil {
		return err
	}
	var version int64
	err = tx.QueryRow(ctx, `SELECT version FROM insider_podcast_show WHERE singleton=true FOR UPDATE`).Scan(&version)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if version != expected {
		return ErrEditorialConflict
	}
	next.Version = version + 1
	next.UpdatedBy = user.PersonID
	next.UpdatedAt = time.Now().UTC()
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_podcast_show(singleton,version,settings) VALUES(true,$1,$2) ON CONFLICT(singleton) DO UPDATE SET version=excluded.version,settings=excluded.settings`, next.Version, raw)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
