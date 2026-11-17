package insider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp"
	"golang.org/x/sync/singleflight"
)

const socialCardDesign = "insider-1"
const socialCardWidth, socialCardHeight = 1200, 630
const socialImageLimit = 8 << 20

type socialMetadata struct {
	Title, Description, URL, Image, ImageAlt, Type string
	Published                                      string
}

// Only publicly visible publication fields enter a public card. Never use the
// body, private media URLs, assignments, or a pending editorial revision.
type socialCardData struct {
	Kind                                                            ContentKind
	Title, Description, Series, Cover, Byline, Date, Duration, Host string
}

func (server *Server) socialData(publication *Publication) socialCardData {
	host := "insider.btcpp.dev"
	if publication == nil {
		return socialCardData{Title: "Inside Bitcoin. Beyond the headlines.", Description: "Bitcoin news, technical deep dives, and conversations with the builders.", Series: "THE INSIDE SCOOP", Host: host}
	}
	data := socialCardData{Kind: publication.Kind, Title: compactSocialText(publication.Title, 400), Description: compactSocialText(publication.Dek, 300), Series: publication.Series.Label(), Cover: publication.CoverURL, Host: host}
	names := make([]string, 0, len(publication.Authors))
	for _, author := range publication.Authors {
		if name := strings.TrimSpace(author.Name); name != "" {
			names = append(names, name)
		}
	}
	data.Byline = compactSocialText(strings.Join(names, " / "), 120)
	if publication.PublishedAt != nil {
		data.Date = strings.ToUpper(publication.PublishedAt.In(server.location).Format("02 Jan 2006"))
	}
	if (publication.Kind == KindPodcast || publication.Kind == KindVideo) && publication.Media != nil && publication.Media.Duration > 0 {
		data.Duration = formatDuration(publication.Media.Duration)
		data.Duration = strings.TrimPrefix(data.Duration, "00:")
	}
	return data
}

func compactSocialText(value string, limit int) string {
	text := []rune(strings.Join(strings.Fields(value), " "))
	if len(text) > limit {
		return string(text[:limit-1]) + "…"
	}
	return string(text)
}

func socialCardVersion(data socialCardData) string {
	payload, _ := json.Marshal(data)
	digest := sha256.Sum256(append([]byte(socialCardDesign+"\x00"), payload...))
	return hex.EncodeToString(digest[:12])
}

func (server *Server) socialMetadata(publication *Publication) *socialMetadata {
	data := server.socialData(publication)
	base := strings.TrimRight(server.config.BaseURL, "/")
	page, path, title, kind := base+"/", "/social/site.jpg", "bitcoin++ Insider Edition — Bitcoin news, analysis & interviews", "website"
	if publication != nil {
		page = base + "/p/" + url.PathEscape(publication.Slug)
		path = "/p/" + url.PathEscape(publication.Slug) + "/social.jpg"
		title, kind = publication.Title, "article"
	}
	meta := &socialMetadata{Title: title, Description: data.Description, URL: page, Image: base + path + "?v=" + socialCardVersion(data), ImageAlt: socialKindLabel(data.Kind) + ": " + data.Title + " — bitcoin++ Insider Edition", Type: kind}
	if publication != nil && publication.PublishedAt != nil {
		meta.Published = publication.PublishedAt.UTC().Format(time.RFC3339)
	}
	return meta
}

func (server *Server) siteSocialCard(w http.ResponseWriter, r *http.Request) {
	server.serveSocialCard(w, r, server.socialData(nil), false)
}

func (server *Server) publicationSocialCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	server.serveSocialCard(w, r, server.socialData(publication), false)
}

func (server *Server) previewSocialCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	user, _ := server.sessions.Current(r)
	if err != nil || !user.CanViewPublication(publication) {
		http.NotFound(w, r)
		return
	}
	server.serveSocialCard(w, r, server.socialData(publicationForEditing(publication)), true)
}

type socialCardEntry struct {
	JPEG    []byte
	ETag    string
	Expires time.Time
	Retry   bool
}
type socialCardCache struct {
	mu      sync.Mutex
	entries map[string]socialCardEntry
	flight  singleflight.Group
	slots   chan struct{}
	client  *http.Client
}

func newSocialCardCache() *socialCardCache {
	return &socialCardCache{entries: make(map[string]socialCardEntry), slots: make(chan struct{}, 2), client: newSocialImageClient()}
}

func (server *Server) serveSocialCard(w http.ResponseWriter, r *http.Request, data socialCardData, private bool) {
	version := socialCardVersion(data)
	if !private && r.URL.Query().Get("v") != "" && r.URL.Query().Get("v") != version {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, r.URL.Path+"?v="+version, http.StatusTemporaryRedirect)
		return
	}
	entry, err := server.cachedSocialCard(r.Context(), data, private)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		server.internalError(w, err)
		return
	}
	if private {
		w.Header().Set("Cache-Control", "private, no-store")
	} else if entry.Retry {
		w.Header().Set("Cache-Control", "public, max-age=60")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("ETag", entry.ETag)
	http.ServeContent(w, r, "insider.jpg", time.Time{}, bytes.NewReader(entry.JPEG))
}

func (server *Server) cachedSocialCard(ctx context.Context, data socialCardData, private bool) (socialCardEntry, error) {
	cache := server.socialCards
	key := socialCardVersion(data)
	if private {
		key = "private:" + key
	}
	cache.mu.Lock()
	entry, exists := cache.entries[key]
	cache.mu.Unlock()
	if exists && time.Now().Before(entry.Expires) {
		return entry, nil
	}
	result := cache.flight.DoChan(key, func() (any, error) {
		cache.mu.Lock()
		entry, exists := cache.entries[key]
		cache.mu.Unlock()
		if exists && time.Now().Before(entry.Expires) {
			return entry, nil
		}
		select {
		case cache.slots <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		defer func() { <-cache.slots }()
		cover, coverErr := server.socialCover(ctx, data.Cover)
		jpeg, err := renderSocialCard(data, cover)
		if err != nil {
			return nil, err
		}
		digest := sha256.Sum256(jpeg)
		entry = socialCardEntry{JPEG: jpeg, ETag: `"` + hex.EncodeToString(digest[:16]) + `"`, Expires: time.Now().Add(6 * time.Hour), Retry: coverErr != nil}
		if entry.Retry {
			entry.Expires = time.Now().Add(time.Minute)
		}
		cache.mu.Lock()
		// At most 64 JPEGs, each 1200x630. Expired/private variants cannot grow
		// the process without bound, even when many posts are being edited.
		if len(cache.entries) >= 64 {
			oldestKey := ""
			oldest := time.Now().Add(24 * time.Hour)
			for k, v := range cache.entries {
				if v.Expires.Before(oldest) {
					oldestKey, oldest = k, v.Expires
				}
			}
			delete(cache.entries, oldestKey)
		}
		cache.entries[key] = entry
		cache.mu.Unlock()
		return entry, nil
	})
	select {
	case <-ctx.Done():
		return socialCardEntry{}, ctx.Err()
	case result := <-result:
		if result.Err != nil {
			return socialCardEntry{}, result.Err
		}
		return result.Val.(socialCardEntry), nil
	}
}

func (server *Server) socialCover(ctx context.Context, raw string) (image.Image, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	base, err := url.Parse(server.config.BaseURL)
	if err != nil {
		return nil, err
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	ref = base.ResolveReference(ref)
	if ref.User != nil {
		return nil, errors.New("invalid cover URL")
	}
	if ref.Scheme == base.Scheme && ref.Host == base.Host {
		if strings.HasPrefix(ref.Path, "/static/") {
			file, err := webFiles.Open("web" + ref.Path)
			if err != nil {
				return nil, err
			}
			defer file.Close()
			return decodeSocialImage(file)
		}
		if local, ok := server.assets.(*LocalAssetStorage); ok && strings.HasPrefix(ref.Path, "/media/") {
			root, err := os.OpenRoot(local.root)
			if err != nil {
				return nil, err
			}
			defer root.Close()
			file, err := root.Open(strings.TrimPrefix(ref.Path, "/media/"))
			if err != nil {
				return nil, err
			}
			defer file.Close()
			return decodeSocialImage(file)
		}
	}
	if !validSocialImageURL(ref) {
		return nil, errors.New("invalid cover URL")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "bitcoin++ Insider image preview")
	request.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/gif")
	response, err := server.socialCards.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover response: %d", response.StatusCode)
	}
	return decodeSocialImage(response.Body)
}

func decodeSocialImage(reader io.Reader) (image.Image, error) {
	payload, err := io.ReadAll(io.LimitReader(reader, socialImageLimit+1))
	if err != nil {
		return nil, err
	}
	if len(payload) > socialImageLimit {
		return nil, errors.New("cover exceeds image byte limit")
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if config.Width < 1 || config.Height < 1 || config.Width > 8192 || config.Height > 8192 || int64(config.Width)*int64(config.Height) > 16_000_000 {
		return nil, errors.New("cover exceeds image pixel limit")
	}
	decoded, _, err := image.Decode(bytes.NewReader(payload))
	return decoded, err
}

func validSocialImageURL(target *url.URL) bool {
	return target != nil && target.User == nil && target.Hostname() != "" && (target.Scheme == "https" || target.Scheme == "http") && (target.Port() == "" || target.Port() == "443" || target.Port() == "80")
}

func publicSocialIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || (v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127) || (v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)) {
			return false
		}
	}
	return true
}

func newSocialImageClient() *http.Client {
	transport := &http.Transport{MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 2 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(addresses) == 0 {
			return nil, errors.New("cover host has no addresses")
		}
		for _, address := range addresses {
			if !publicSocialIP(address.IP) {
				return nil, errors.New("cover host is not public")
			}
		}
		// Dial the checked IP, never resolve the hostname a second time.
		return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, net.JoinHostPort(addresses[0].IP.String(), port))
	}
	return &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !validSocialImageURL(r.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}
