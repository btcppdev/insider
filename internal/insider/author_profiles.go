package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	authorProfileTTL     = 5 * time.Minute
	authorProfileRetry   = time.Minute
	authorProfileTimeout = 2 * time.Second
	authorProfileLimit   = 512
)

type authorProfileEntry struct {
	Author  Author
	Expires time.Time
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
	if server.config.DemoMode || server.config.BitcoinPlusPlus == "" || !validUUID(saved.PersonID) {
		return saved
	}
	entry, ok := server.authorProfiles.get(saved.PersonID)
	if !ok {
		if ctx.Err() != nil {
			return saved
		}
		result := server.authorProfiles.flight.DoChan(saved.PersonID, func() (any, error) {
			if entry, ok := server.authorProfiles.get(saved.PersonID); ok {
				return entry, nil
			}
			// One cancelled reader must not cancel a lookup shared by other readers.
			lookup, cancel := context.WithTimeout(context.WithoutCancel(ctx), authorProfileTimeout)
			defer cancel()
			author, err := server.fetchPublicAuthor(lookup, saved.PersonID)
			ttl := authorProfileTTL
			if err != nil {
				ttl = authorProfileRetry
				server.logger.Printf("public author profile %s: %v", saved.PersonID, err)
			}
			entry := authorProfileEntry{Author: author, Expires: time.Now().Add(ttl)}
			server.authorProfiles.put(saved.PersonID, entry)
			return entry, nil
		})
		select {
		case <-ctx.Done():
			return saved
		case resolved := <-result:
			entry = resolved.Val.(authorProfileEntry)
		}
	}
	if entry.Author.PersonID == saved.PersonID {
		saved.Name, saved.PublicID = entry.Author.Name, entry.Author.PublicID
		saved.PhotoURL, saved.ProfileURL = entry.Author.PhotoURL, entry.Author.ProfileURL
	}
	return saved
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
