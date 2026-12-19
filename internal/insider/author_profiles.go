package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	authorProfileTTL      = 5 * time.Minute
	authorProfileRetry    = time.Minute
	authorProfileTimeout  = 2 * time.Second
	authorProfileLimit    = 512
	authorProfileStaleTTL = time.Hour
)

type authorProfileEntry struct {
	Author    Author
	Expires   time.Time
	FetchedAt time.Time
}

type authorProfileCache struct {
	mu      sync.Mutex
	entries map[string]authorProfileEntry
	flight  singleflight.Group
}

func newAuthorProfileCache() *authorProfileCache {
	return &authorProfileCache{entries: make(map[string]authorProfileEntry)}
}

func (cache *authorProfileCache) get(id string) (authorProfileEntry, bool) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	entry, ok := cache.entries[id]
	return entry, ok && time.Now().Before(entry.Expires)
}

func (cache *authorProfileCache) put(id string, entry authorProfileEntry) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if _, exists := cache.entries[id]; !exists && len(cache.entries) >= authorProfileLimit {
		var oldest string
		for key, value := range cache.entries {
			if oldest == "" || value.Expires.Before(cache.entries[oldest].Expires) {
				oldest = key
			}
		}
		delete(cache.entries, oldest)
	}
	cache.entries[id] = entry
}

// displayAuthor refreshes presentation only. The saved identity, historical
// credit, editorial permissions and signed delivery snapshots remain untouched.
func (server *Server) displayAuthor(ctx context.Context, saved Author) Author {
	saved.PhotoURL = bitcoinPlusPlusPhotoURL(server.config.BitcoinPlusPlus, saved.PhotoURL)
	if server.config.DemoMode || server.config.BitcoinPlusPlus == "" || !validUUID(saved.PersonID) {
		return saved
	}
	entry, ok := server.authorProfiles.get(saved.PersonID)
	fallback := saved
	if entry.Author.PersonID == saved.PersonID && time.Since(entry.FetchedAt) < authorProfileStaleTTL {
		fallback = authorPresentation(saved, entry.Author)
	}
	if !ok {
		if ctx.Err() != nil {
			return fallback
		}
		result := server.authorProfiles.flight.DoChan(saved.PersonID, func() (any, error) {
			cached, fresh := server.authorProfiles.get(saved.PersonID)
			if fresh {
				return cached, nil
			}
			// One cancelled reader must not cancel a lookup shared by other readers.
			lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), authorProfileTimeout)
			defer cancel()
			author, err := server.fetchPublicAuthor(lookup, saved.PersonID)
			ttl := authorProfileTTL
			fetchedAt := time.Now()
			if err != nil {
				ttl = authorProfileRetry
				if cached.Author.PersonID == saved.PersonID && time.Since(cached.FetchedAt) < authorProfileStaleTTL {
					author, fetchedAt = cached.Author, cached.FetchedAt
				}
				server.logger.Printf("public author profile %s: %v", saved.PersonID, err)
			}
			entry := authorProfileEntry{Author: author, Expires: time.Now().Add(ttl), FetchedAt: fetchedAt}
			server.authorProfiles.put(saved.PersonID, entry)
			return entry, nil
		})
		select {
		case <-ctx.Done():
			return fallback
		case resolved := <-result:
			entry = resolved.Val.(authorProfileEntry)
		}
	}
	if entry.Author.PersonID == saved.PersonID {
		return authorPresentation(saved, entry.Author)
	}
	return saved
}

func authorPresentation(saved, current Author) Author {
	saved.Name, saved.PublicID = current.Name, current.PublicID
	saved.PhotoURL, saved.ProfileURL = current.PhotoURL, current.ProfileURL
	return saved
}

// Only call this for a public credit, never a private payment identity. Photos
// are refreshed for display rather than added to the historical payment record.
func (server *Server) displayContributor(ctx context.Context, credit PublicAccessCredit) Author {
	saved := Author{PersonID: credit.PersonID, PublicID: credit.PublicID, Name: credit.Name, ProfileURL: credit.ProfileURL}
	if !validUUID(credit.PersonID) {
		return saved
	}
	deleted, err := server.store.AccountDeleted(ctx, credit.PersonID)
	if err != nil || deleted {
		saved.PublicID, saved.ProfileURL = "", ""
		return saved
	}
	current := server.displayAuthor(ctx, saved)
	current.Name = credit.Name // Keep the name credited at contribution time.
	return current
}

var bitcoinPlusPlusPhotoFilename = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9._-]*\.(avif|gif|jpe?g|png|webp)$`)

// The bitcoin++ identity API's legacy photo field is a speaker object filename,
// not a path on btcpp.dev. Repair previously saved root URLs at display time too,
// without rewriting historical credits or signed publication content.
func bitcoinPlusPlusPhotoURL(baseURL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if bitcoinPlusPlusPhotoFilename.MatchString(raw) {
		return "https://btcpp.nyc3.digitaloceanspaces.com/speakers/" + raw
	}
	resolved := resolveRemoteURL(baseURL, raw)
	u, err := url.Parse(resolved)
	if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	filename := strings.TrimPrefix(u.Path, "/")
	if u.Host == "btcpp.dev" && u.RawQuery == "" && u.Fragment == "" && bitcoinPlusPlusPhotoFilename.MatchString(filename) {
		return "https://btcpp.nyc3.digitaloceanspaces.com/speakers/" + filename
	}
	return resolved
}

func (server *Server) fetchPublicAuthor(ctx context.Context, personID string) (Author, error) {
	base, err := url.Parse(strings.TrimRight(server.config.BitcoinPlusPlus, "/") + "/")
	if err != nil || base.Host == "" || base.User != nil || (base.Scheme != "https" && base.Scheme != "http") {
		return Author{}, errors.New("invalid bitcoin++ profile base URL")
	}
	endpoint := base.ResolveReference(&url.URL{Path: "api/v1/people/" + personID})
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return Author{}, err
	}
	request.Header.Set("Accept", "application/json")
	client := *server.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return Author{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Author{}, fmt.Errorf("bitcoin++ returned %s", response.Status)
	}
	var payload struct {
		Data struct {
			ID         string `json:"id"`
			PublicID   string `json:"public_id"`
			Name       string `json:"name"`
			AvatarURL  string `json:"avatar_url"`
			ProfileURL string `json:"profile_url"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&payload); err != nil {
		return Author{}, err
	}
	data := payload.Data
	if data.ID != personID || strings.TrimSpace(data.Name) == "" || strings.TrimSpace(data.PublicID) == "" {
		return Author{}, errors.New("public profile does not match the linked author")
	}
	profile, err := publicAuthorURL(base, data.ProfileURL)
	if err != nil || profile == "" {
		return Author{}, errors.New("invalid public profile URL")
	}
	profileURL, _ := url.Parse(profile)
	if profileURL.Scheme != base.Scheme || profileURL.Host != base.Host || !strings.HasPrefix(profileURL.Path, "/whois/") {
		return Author{}, errors.New("profile URL is not on bitcoin++")
	}
	photo, err := publicAuthorURL(base, data.AvatarURL)
	if err != nil {
		return Author{}, err
	}
	return Author{PersonID: personID, PublicID: data.PublicID, Name: strings.TrimSpace(data.Name), PhotoURL: photo, ProfileURL: profile}, nil
}

func publicAuthorURL(base *url.URL, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	reference, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	target := base.ResolveReference(reference)
	if target.User != nil || target.Host == "" || (target.Scheme != "https" && target.Scheme != "http") || (base.Scheme == "https" && target.Scheme != "https") {
		return "", errors.New("invalid public author image or profile URL")
	}
	return target.String(), nil
}
