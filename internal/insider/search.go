package insider

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type searchSection struct {
	Series PublicationSeries
	Count  int
	URL    string
}

type searchPage struct {
	Section                                     PublicationSeries
	Sections                                    []searchSection
	Count, AllCount                             int
	AllURL, ClearQueryURL, PreviousURL, NextURL string
}

func searchURL(query string, section PublicationSeries, page int) string {
	values := url.Values{}
	if query != "" {
		values.Set("q", query)
	}
	if section != "" {
		values.Set("section", string(section))
	}
	if page > 1 {
		values.Set("page", strconv.Itoa(page))
	}
	if len(values) == 0 {
		return "/search"
	}
	return "/search?" + values.Encode()
}

func (server *Server) sectionSearch(w http.ResponseWriter, r *http.Request) {
	section := PublicationSeries(r.PathValue("section"))
	if section == "" {
		section = PublicationSeries(r.URL.Query().Get("section"))
	}
	if section != "" && !section.Valid() {
		http.NotFound(w, r)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	http.Redirect(w, r, searchURL(strings.TrimSpace(r.URL.Query().Get("q")), section, page), http.StatusMovedPermanently)
}

func (server *Server) search(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	section := PublicationSeries(r.URL.Query().Get("section"))
	if section != "" && !section.Valid() {
		http.NotFound(w, r)
		return
	}
	items, err := server.store.List(r.Context(), false)
	if err != nil {
		server.internalError(w, err)
		return
	}
	sections := archiveSections(items)
	if query != "" {
		// Filter the complete ranked result set before paginating so a section
		// cannot disappear behind the first forty matches in other sections.
		items, err = server.store.Search(r.Context(), query, 0)
		if err != nil {
			server.internalError(w, err)
			return
		}
	}
	page := &searchPage{Section: section, AllCount: len(items), AllURL: searchURL(query, "", 1), ClearQueryURL: searchURL("", section, 1)}
	counts := make(map[PublicationSeries]int)
	var filtered []*Publication
	for _, item := range items {
		counts[item.Series]++
		if section == "" || item.Series == section {
			filtered = append(filtered, item)
		}
	}
	foundSection := section == ""
	for _, entry := range sections {
		page.Sections = append(page.Sections, searchSection{entry.Series, counts[entry.Series], searchURL(query, entry.Series, 1)})
		foundSection = foundSection || entry.Series == section
	}
	if !foundSection {
		page.Sections = append(page.Sections, searchSection{section, 0, searchURL(query, section, 1)})
	}
	page.Count = len(filtered)
	const pageSize = 24
	pageNumber, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if pageNumber < 1 {
		pageNumber = 1
	}
	if pageNumber > max(1, (len(filtered)+pageSize-1)/pageSize) {
		http.NotFound(w, r)
		return
	}
	if pageNumber > 1 {
		page.PreviousURL = searchURL(query, section, pageNumber-1)
	}
	if pageNumber*pageSize < len(filtered) {
		page.NextURL = searchURL(query, section, pageNumber+1)
	}
	start := (pageNumber - 1) * pageSize
	filtered = filtered[start:min(start+pageSize, len(filtered))]
	title := "Explore Insider"
	if section != "" {
		title = section.Label() + " · Insider"
	}
	server.render(w, r, "search.tmpl", pageData{Title: title, Description: "Search bitcoin++ Insider Edition and browse articles by section.", CanonicalURL: strings.TrimRight(server.config.BaseURL, "/") + searchURL(query, section, pageNumber), Query: query, Search: page, Publications: filtered})
}
