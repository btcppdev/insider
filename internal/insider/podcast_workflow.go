package insider

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type podcastCheck struct {
	Label   string `json:"label"`
	State   string `json:"state"`
	Message string `json:"message"`
}
type podcastEpisodeRow struct {
	Publication *Publication `json:"-"`
	ID          string       `json:"id"`
	Title       string       `json:"title"`
	Status      string       `json:"status"`
	FeedStatus  string       `json:"feed_status"`
	PublishTime string       `json:"publish_time,omitempty"`
}
type podcastDesk struct {
	Show        PodcastShow         `json:"show"`
	FeedURL     string              `json:"feed_url"`
	Episodes    []podcastEpisodeRow `json:"episodes"`
	Checks      []podcastCheck      `json:"checks"`
	Categories  []string            `json:"-"`
	Ready       bool                `json:"ready_for_submission"`
	Checked     bool                `json:"hosting_checked"`
	PublicCount int                 `json:"public_episode_count"`
}

func (s *Server) podcastDesk(ctx context.Context, probe bool) (*podcastDesk, error) {
	show, err := s.podcastShow(ctx)
	if err != nil {
		return nil, err
	}
	items, err := s.store.List(ctx, true)
	if err != nil {
		return nil, err
	}
	d := &podcastDesk{Show: show, FeedURL: strings.TrimRight(s.config.BaseURL, "/") + "/podcast/feed.xml", Categories: podcastCategories, Checked: probe, Ready: probe, Episodes: []podcastEpisodeRow{}, Checks: []podcastCheck{}}
	add := func(label, state, message string) {
		d.Checks = append(d.Checks, podcastCheck{label, state, message})
		if state != "passed" {
			d.Ready = false
		}
	}
	if err = show.Validate(); err != nil {
		add("Show details", "needed", err.Error())
	} else if show.OwnerEmail == "" {
		add("Contact email", "needed", "Add the public contact email used for directory verification.")
	} else {
		add("Show details", "passed", "Title, description, author, category, language, and contact are set.")
	}
	if !publicPodcastURL(d.FeedURL) {
		add("Feed address", "needed", "Use the public HTTPS address when submitting your show.")
	} else {
		add("Feed address", "passed", d.FeedURL)
	}
	now := time.Now()
	public := podcastFeedEpisodes(items, now)
	selected := make(map[string]bool, len(public))
	for _, p := range public {
		selected[p.ID] = true
	}
	d.PublicCount = len(public)
	for _, p := range items {
		if p.Kind != KindPodcast {
			continue
		}
		row := podcastEpisodeRow{Publication: p, ID: p.ID, Title: p.Title, Status: strings.ReplaceAll(string(p.Status), "_", " "), FeedStatus: "Draft · not in feed"}
		if p.PublishAt != nil {
			row.PublishTime = p.PublishAt.In(s.location).Format("Jan 2, 2006 · 3:04 PM MST")
		}
		if p.Status == StatusScheduled {
			row.FeedStatus = "Scheduled · not in feed"
		}
		if p.Status == StatusPublished {
			row.FeedStatus = "Protected · not in public feed"
			if p.EffectiveAccess(now) == AccessPublic {
				if err = p.podcastMediaError(); err != nil {
					row.FeedStatus = "Audio needs attention"
					add(p.Title, "needed", err.Error())
				} else if !podcastFeedEligible(p, now) {
					row.FeedStatus = "Not yet released"
				} else {
					if !selected[p.ID] {
						row.FeedStatus = "Duplicate episode · needs attention"
						add(p.Title, "needed", "Another episode uses this GUID or audio URL. Each episode needs its own identity and file.")
					} else {
						row.FeedStatus = "In RSS feed"
					}
				}
			}
		}
		d.Episodes = append(d.Episodes, row)
	}
	if d.PublicCount == 0 {
		add("First episode", "needed", "Publish at least one public episode or trailer before submitting the feed.")
	} else {
		noun := "episodes"
		if d.PublicCount == 1 {
			noun = "episode"
		}
		add("Episodes", "passed", fmt.Sprintf("%d public %s in the feed.", d.PublicCount, noun))
	}
	if !probe {
		add("Artwork and audio hosting", "unchecked", "Run feed checks to verify artwork, audio downloads, and seeking.")
		return d, nil
	}
	// Bound work to this user-requested check; there are no background requests
	// to user-supplied URLs. The transport pins publicly resolved IPs.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	client := newSocialImageClient()
	client.Timeout = 6 * time.Second
	client.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !publicPodcastURL(r.URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	defer client.CloseIdleConnections()
	if err = checkPodcastArtwork(ctx, client, show.ArtworkURL); err != nil {
		add("Show artwork", "needed", err.Error())
	} else {
		add("Show artwork", "passed", "Public square JPG/PNG, 1400–3000 pixels, without transparency.")
	}
	for _, p := range public {
		if err = checkPodcastAudio(ctx, client, p.Media); err != nil {
			add(p.Title, "needed", err.Error())
		} else {
			add(p.Title, "passed", "Audio is publicly downloadable and supports seeking; file size matches.")
		}
	}
	return d, nil
}

func podcastRequest(ctx context.Context, client *http.Client, method, raw, byteRange string) (*http.Response, error) {
	if !publicPodcastURL(raw) {
		return nil, fmt.Errorf("use a public HTTPS URL")
	}
	r, err := http.NewRequestWithContext(ctx, method, raw, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "bitcoin++ Insider podcast validator")
	r.Header.Set("Accept-Encoding", "identity")
	if byteRange != "" {
		r.Header.Set("Range", byteRange)
	}
	return client.Do(r)
}

func checkPodcastArtwork(ctx context.Context, client *http.Client, raw string) error {
	head, err := podcastRequest(ctx, client, "HEAD", raw, "")
	if err != nil {
		return fmt.Errorf("artwork could not be fetched from its public URL")
	}
	head.Body.Close()
	if head.StatusCode != http.StatusOK {
		return fmt.Errorf("artwork HEAD request returned HTTP %d", head.StatusCode)
	}
	r, err := podcastRequest(ctx, client, "GET", raw, "")
	if err != nil {
		return fmt.Errorf("artwork could not be fetched from its public URL")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("artwork returned HTTP %d", r.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, socialImageLimit+1))
	if err != nil || len(data) > socialImageLimit {
		return fmt.Errorf("artwork must be a JPG/PNG smaller than 8 MB")
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		return fmt.Errorf("use JPG or PNG artwork; SVG is not supported by podcast directories")
	}
	if c.Width != c.Height || c.Width < 1400 || c.Width > 3000 {
		return fmt.Errorf("artwork must be square, between 1400 and 3000 pixels")
	}
	if format == "png" && (len(data) < 26 || data[25] == 4 || data[25] == 6 || pngHasTransparency(data)) {
		return fmt.Errorf("export PNG artwork without an alpha channel, or use JPG")
	}
	return nil
}

func pngHasTransparency(data []byte) bool {
	// Walk PNG chunks; looking for a byte substring could match compressed data.
	for offset := 8; offset+12 <= len(data); {
		n := int64(data[offset])<<24 | int64(data[offset+1])<<16 | int64(data[offset+2])<<8 | int64(data[offset+3])
		if n > int64(len(data)-offset-12) {
			return true
		}
		if string(data[offset+4:offset+8]) == "tRNS" {
			return true
		}
		offset += int(n) + 12
	}
	return false
}

func checkPodcastAudio(ctx context.Context, client *http.Client, m *Media) error {
	r, err := podcastRequest(ctx, client, "HEAD", m.URL, "")
	if err != nil {
		return fmt.Errorf("audio URL is not publicly accessible")
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("audio HEAD request returned HTTP %d", r.StatusCode)
	}
	if r.ContentLength != m.Bytes {
		return fmt.Errorf("audio size differs from the episode's saved file size")
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != m.MIMEType && !(mediaType == "audio/mp4" && m.MIMEType == "audio/x-m4a") {
		return fmt.Errorf("audio Content-Type differs from the episode's saved MIME type")
	}
	r, err = podcastRequest(ctx, client, "GET", m.URL, "bytes=0-0")
	if err != nil {
		return fmt.Errorf("audio byte-range request failed")
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusPartialContent || r.Header.Get("Content-Range") != "bytes 0-0/"+strconv.FormatInt(m.Bytes, 10) {
		return fmt.Errorf("audio host must support HTTP byte-range requests for playback and seeking")
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 2))
	if err != nil || len(data) != 1 {
		return fmt.Errorf("audio host returned an invalid byte range")
	}
	return nil
}
