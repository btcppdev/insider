package insider

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

type archiveSection struct {
	Series PublicationSeries
	Count  int
}

type archiveAuthor struct {
	Author  Author
	Count   int
	key     string
	aliases map[string]bool
}

type archivePage struct {
	Heading     string
	Directory   string
	Sections    []archiveSection
	Authors     []archiveAuthor
	Author      *Author
	Section     PublicationSeries
	Count       int
	PreviousURL string
	NextURL     string
}

func authorIdentity(author Author) string {
	if author.PersonID != "" {
		return "person:" + author.PersonID
	}
	if author.LegacyID != "" {
		return "legacy:" + author.LegacyID
	}
	if author.PublicID != "" {
		return "public:" + author.PublicID
	}
	return "credit:" + author.Name + ":" + author.ProfileURL
}

func authorArchiveSlug(author Author) string {
	if author.PublicID != "" && slugify(author.PublicID) == author.PublicID {
		return author.PublicID
	}
	if validUUID(author.PersonID) {
		return author.PersonID
	}
	return fmt.Sprintf("credit-%x", sha256.Sum256([]byte(authorIdentity(author))))
}

func authorArchiveURL(author Author) string { return "/authors/" + authorArchiveSlug(author) }

func sectionArchiveURL(publication *Publication) string {
	if publication == nil || !publication.Series.Valid() {
		return "/archive"
	}
	return "/sections/" + string(publication.Series)
}

func archiveSections(items []*Publication) []archiveSection {
	counts := make(map[PublicationSeries]int)
	for _, p := range items {
		counts[p.Series]++
	}
	var sections []archiveSection
	for _, series := range []PublicationSeries{SeriesArticles, SeriesLastWeekInBitcoin, SeriesBitcoinCore, SeriesDeepDives, SeriesInterviews, SeriesPodcasts, SeriesFridayShow} {
		if counts[series] > 0 {
			sections = append(sections, archiveSection{series, counts[series]})
		}
	}
	return sections
}

func (server *Server) archiveAuthors(ctx context.Context, items []*Publication) []archiveAuthor {
	byIdentity := make(map[string]*archiveAuthor)
	for _, p := range items {
		seen := make(map[string]bool)
		for _, author := range p.Authors {
			if strings.TrimSpace(author.Name) == "" {
				continue
			}
			key := authorIdentity(author)
			entry := byIdentity[key]
			if entry == nil {
				entry = &archiveAuthor{Author: author, key: key, aliases: make(map[string]bool)}
				byIdentity[key] = entry
			}
			entry.aliases[authorArchiveSlug(author)] = true
			if validUUID(author.PersonID) {
				entry.aliases[author.PersonID] = true
			}
			if !seen[key] {
				entry.Count++
				seen[key] = true
			}
		}
	}
	// Resolve each unique person once, within a shared deadline. Archives still
	// work from saved credits when the public profile service is unavailable.
	ctx, cancel := context.WithTimeout(ctx, authorProfileTimeout)
	defer cancel()
	result := make([]archiveAuthor, 0, len(byIdentity))
	for _, entry := range byIdentity {
		entry.Author = server.displayAuthor(ctx, entry.Author)
		entry.aliases[authorArchiveSlug(entry.Author)] = true
		result = append(result, *entry)
	}
	sort.Slice(result, func(i, j int) bool {
		left, right := strings.ToLower(result[i].Author.Name), strings.ToLower(result[j].Author.Name)
		if left == right {
			return result[i].key < result[j].key
		}
		return left < right
	})
	return result
}

func (server *Server) archive(w http.ResponseWriter, r *http.Request) {
	items, err := server.store.List(r.Context(), false)
	if err != nil {
		server.internalError(w, err)
		return
	}
	page := &archivePage{Heading: "All stories", Sections: archiveSections(items)}
	section := PublicationSeries(r.PathValue("section"))
	if section == "" {
		section = PublicationSeries(r.URL.Query().Get("section"))
	}
	if section != "" && !section.Valid() {
		http.NotFound(w, r)
		return
	}
	page.Section = section
	authorSlug := r.PathValue("author")
	if authorSlug == "" {
		authorSlug = r.URL.Query().Get("author")
	}
	if r.URL.Path == "/sections" {
		page.Heading, page.Directory = "Sections", "sections"
	}
	if r.URL.Path == "/authors" {
		page.Heading, page.Directory = "Authors", "authors"
	}
	var authorKey string
	if authorSlug != "" || page.Directory == "authors" {
		page.Authors = server.archiveAuthors(r.Context(), items)
		if authorSlug != "" {
			for _, entry := range page.Authors {
				if entry.aliases[authorSlug] {
					authorKey = entry.key
					author := entry.Author
					page.Author = &author
					page.Heading = author.Name
					break
				}
			}
			if page.Author == nil {
				http.NotFound(w, r)
				return
			}
		}
	}
	var filtered []*Publication
	for _, p := range items {
		if section != "" && p.Series != section {
			continue
		}
		if authorKey != "" {
			found := false
			for _, author := range p.Authors {
				if authorIdentity(author) == authorKey {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		filtered = append(filtered, p)
	}
	if authorKey == "" && section != "" {
		page.Heading = section.Label()
	}
	page.Count = len(filtered)
	const pageSize = 24
	pageNumber, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if pageNumber < 1 {
		pageNumber = 1
	}
	lastPage := max(1, (len(filtered)+pageSize-1)/pageSize)
	if pageNumber > lastPage {
		http.NotFound(w, r)
		return
	}
	pageURL := func(number int) string {
		query := url.Values{}
		if r.PathValue("section") == "" && section != "" {
			query.Set("section", string(section))
		}
		if r.PathValue("author") == "" && authorSlug != "" {
			query.Set("author", authorSlug)
		}
		if number > 1 {
			query.Set("page", strconv.Itoa(number))
		}
		if len(query) == 0 {
			return r.URL.Path
		}
		return r.URL.Path + "?" + query.Encode()
	}
	if pageNumber > 1 {
		page.PreviousURL = pageURL(pageNumber - 1)
	}
	if pageNumber < lastPage {
		page.NextURL = pageURL(pageNumber + 1)
	}
	start := (pageNumber - 1) * pageSize
	filtered = filtered[start:min(start+pageSize, len(filtered))]
	server.render(w, r, "archive.tmpl", pageData{Title: page.Heading + " · bitcoin++ Insider Edition", Description: "Browse bitcoin++ Insider Edition by section and author.", BodyClass: "search-page-body", Archive: page, Publications: filtered})
}
