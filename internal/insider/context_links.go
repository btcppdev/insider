package insider

import (
	"context"
	stdhtml "html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	maxArticleContextLinks = 4
	contextLinkBodyLimit   = 1 << 20
)

var (
	contextAnchorPattern = regexp.MustCompile(`(?is)<a\b([^>]*)>(.*?)</a>`)
	contextMetaPattern   = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	contextTitlePattern  = regexp.MustCompile(`(?is)<title\b[^>]*>(.*?)</title>`)
	contextAttrPattern   = regexp.MustCompile(`(?is)([a-z_:][a-z0-9:._-]*)\s*=\s*("[^"]*"|'[^']*')`)
	contextTagPattern    = regexp.MustCompile(`(?is)<[^>]+>`)
)

type articleContextLink struct {
	URL         string
	Title       string
	Description string
	ImageURL    string
	Kind        string
}

type contextLinkCacheEntry struct {
	Link      articleContextLink
	ExpiresAt time.Time
}

func (server *Server) articleContextLinks(ctx context.Context, renderedHTML string) []articleContextLink {
	links := extractArticleContextLinks(renderedHTML, server.config.BitcoinPlusPlus)
	if len(links) == 0 {
		return nil
	}

	var wait sync.WaitGroup
	for index := range links {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			links[index] = server.enrichArticleContextLink(ctx, links[index])
		}(index)
	}
	wait.Wait()
	return links
}

func extractArticleContextLinks(renderedHTML, bitcoinPlusPlusBase string) []articleContextLink {
	base, err := url.Parse(strings.TrimSpace(bitcoinPlusPlusBase))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil
	}

	seen := make(map[string]bool)
	links := make([]articleContextLink, 0, maxArticleContextLinks)
	for _, match := range contextAnchorPattern.FindAllStringSubmatch(renderedHTML, -1) {
		attributes := parseContextAttributes(match[1])
		target, kind, ok := allowedBitcoinPlusPlusContextURL(attributes["href"], base)
		if !ok || seen[target.String()] {
			continue
		}
		seen[target.String()] = true
		title := compactContextText(contextTagPattern.ReplaceAllString(match[2], " "), 90)
		if title == "" {
			title = contextLinkFallbackTitle(target, kind)
		}
		links = append(links, articleContextLink{
			URL: target.String(), Title: title, Kind: kind,
			Description: contextLinkFallbackDescription(kind),
			ImageURL:    base.ResolveReference(&url.URL{Path: "/static/img/rebrand/breakthroughs.jpg"}).String(),
		})
		if len(links) == maxArticleContextLinks {
			break
		}
	}
	return links
}

func allowedBitcoinPlusPlusContextURL(raw string, base *url.URL) (*url.URL, string, bool) {
	raw = strings.TrimSpace(stdhtml.UnescapeString(raw))
	if raw == "" || base == nil {
		return nil, "", false
	}
	target, err := url.Parse(raw)
	if err != nil {
		return nil, "", false
	}
	target = base.ResolveReference(target)
	if (target.Scheme != "http" && target.Scheme != "https") || !strings.EqualFold(target.Scheme, base.Scheme) || !strings.EqualFold(target.Host, base.Host) || target.User != nil {
		return nil, "", false
	}
	target.Fragment = ""
	path := strings.TrimSuffix(target.EscapedPath(), "/")
	kind := ""
	switch {
	case strings.HasPrefix(path, "/whois/") && len(strings.TrimPrefix(path, "/whois/")) > 0:
		kind = "bitcoin++ profile"
	case strings.HasPrefix(path, "/watch/") && len(strings.TrimPrefix(path, "/watch/")) > 0 && !strings.HasSuffix(path, "/status"):
		kind = "bitcoin++ talk"
	default:
		return nil, "", false
	}
	return target, kind, true
}

func (server *Server) enrichArticleContextLink(ctx context.Context, link articleContextLink) articleContextLink {
	now := time.Now()
	server.contextLinkMu.Lock()
	cached, ok := server.contextLinks[link.URL]
	server.contextLinkMu.Unlock()
	if ok && now.Before(cached.ExpiresAt) {
		return cached.Link
	}

	enriched, success := server.fetchArticleContextLink(ctx, link)
	ttl := 10 * time.Minute
	if success {
		ttl = 12 * time.Hour
	}
	server.contextLinkMu.Lock()
	server.contextLinks[link.URL] = contextLinkCacheEntry{Link: enriched, ExpiresAt: now.Add(ttl)}
	server.contextLinkMu.Unlock()
	return enriched
}

func (server *Server) fetchArticleContextLink(ctx context.Context, link articleContextLink) (articleContextLink, bool) {
	base, err := url.Parse(strings.TrimSpace(server.config.BitcoinPlusPlus))
	if err != nil {
		return link, false
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link.URL, nil)
	if err != nil {
		return link, false
	}
	request.Header.Set("Accept", "text/html,application/xhtml+xml")
	request.Header.Set("User-Agent", "bitcoin++ Insider link preview")

	client := *server.httpClient
	if client.Timeout <= 0 || client.Timeout > 3*time.Second {
		client.Timeout = 3 * time.Second
	}
	client.CheckRedirect = func(request *http.Request, _ []*http.Request) error {
		if _, _, ok := allowedBitcoinPlusPlusContextURL(request.URL.String(), base); !ok {
			return http.ErrUseLastResponse
		}
		return nil
	}
	response, err := client.Do(request)
	if err != nil {
		return link, false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return link, false
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if contentType != "" && !strings.Contains(contentType, "text/html") && !strings.Contains(contentType, "application/xhtml+xml") {
		return link, false
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, contextLinkBodyLimit+1))
	if err != nil || len(body) > contextLinkBodyLimit {
		return link, false
	}

	metadata := parseContextMetadata(string(body))
	if title := cleanContextTitle(metadata["title"]); title != "" {
		link.Title = title
	}
	if description := compactContextText(metadata["description"], 190); description != "" {
		link.Description = description
	}
	if imageURL := resolveContextImage(metadata["image"], link.URL, base); imageURL != "" {
		link.ImageURL = imageURL
	}
	return link, true
}

func parseContextMetadata(markup string) map[string]string {
	metadata := make(map[string]string)
	for _, tag := range contextMetaPattern.FindAllString(markup, -1) {
		attributes := parseContextAttributes(tag)
		key := strings.ToLower(strings.TrimSpace(attributes["property"]))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(attributes["name"]))
		}
		value := compactContextText(attributes["content"], 500)
		switch key {
		case "og:title", "twitter:title":
			if metadata["title"] == "" || key == "og:title" {
				metadata["title"] = value
			}
		case "og:description", "twitter:description", "description":
			if metadata["description"] == "" || key == "og:description" {
				metadata["description"] = value
			}
		case "og:image", "twitter:image":
			if metadata["image"] == "" || key == "og:image" {
				metadata["image"] = value
			}
		}
	}
	if metadata["title"] == "" {
		if match := contextTitlePattern.FindStringSubmatch(markup); len(match) == 2 {
			metadata["title"] = compactContextText(contextTagPattern.ReplaceAllString(match[1], " "), 200)
		}
	}
	return metadata
}

func parseContextAttributes(value string) map[string]string {
	attributes := make(map[string]string)
	for _, match := range contextAttrPattern.FindAllStringSubmatch(value, -1) {
		if len(match) != 3 || len(match[2]) < 2 {
			continue
		}
		attributes[strings.ToLower(match[1])] = stdhtml.UnescapeString(match[2][1 : len(match[2])-1])
	}
	return attributes
}

func resolveContextImage(raw, pageURL string, base *url.URL) string {
	image, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || image == nil {
		return ""
	}
	page, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	image = page.ResolveReference(image)
	if (image.Scheme != "http" && image.Scheme != "https") || image.User != nil {
		return ""
	}
	// Images may be served by the configured site or its CDN, but never through
	// non-HTTP schemes embedded in remote metadata.
	if image.Host == "" || base == nil {
		return ""
	}
	return image.String()
}

func cleanContextTitle(value string) string {
	value = compactContextText(value, 100)
	for _, suffix := range []string{" · bitcoin++", " @ bitcoin++", " | bitcoin++"} {
		value = strings.TrimSpace(strings.TrimSuffix(value, suffix))
	}
	return value
}

func compactContextText(value string, maximum int) string {
	value = strings.Join(strings.Fields(stdhtml.UnescapeString(value)), " ")
	runes := []rune(value)
	if maximum > 0 && len(runes) > maximum {
		return strings.TrimSpace(string(runes[:maximum-1])) + "…"
	}
	return value
}

func contextLinkFallbackTitle(target *url.URL, kind string) string {
	value := target.Path
	if kind == "bitcoin++ profile" {
		value = strings.TrimPrefix(value, "/whois/")
	} else {
		value = strings.TrimPrefix(value, "/watch/")
	}
	value, _ = url.PathUnescape(value)
	return strings.ReplaceAll(strings.Trim(value, "/"), "-", " ")
}

func contextLinkFallbackDescription(kind string) string {
	if kind == "bitcoin++ profile" {
		return "Community profile, projects, and talk archive."
	}
	return "A talk or workshop from the bitcoin++ archive."
}
