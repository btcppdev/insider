package insider

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"golang.org/x/net/html"
)

const (
	maxSubstackCSVBytes  = 256 << 20
	maxSubstackHTMLBytes = 32 << 20
)

type SubstackAuthorMapping struct {
	SubstackID string `json:"substack_id,omitempty"`
	Handle     string `json:"handle,omitempty"`
	Name       string `json:"name,omitempty"`
	Author     Author `json:"author"`
}

type SubstackEpisodeMapping struct {
	GUID            string `json:"guid"`
	URL             string `json:"url,omitempty"`
	MIMEType        string `json:"mime_type,omitempty"`
	Bytes           int64  `json:"bytes,omitempty"`
	DurationSeconds int64  `json:"duration_seconds,omitempty"`
}

type SubstackImportConfig struct {
	Phase                   string                            `json:"phase,omitempty"`
	PostMetadata            map[string]SubstackPostMetadata   `json:"post_metadata,omitempty"`
	DeferredPosts           map[string]string                 `json:"deferred_posts,omitempty"`
	SubscriberStreams       map[string][]string               `json:"subscriber_streams,omitempty"`
	SubscriberSections      map[string][]string               `json:"subscriber_sections,omitempty"`
	AssetURLs               map[string]string                 `json:"asset_urls,omitempty"`
	SubscriberPlanOverrides map[string]SubstackPlanOverride   `json:"subscriber_plan_overrides,omitempty"`
	Authors                 []SubstackAuthorMapping           `json:"authors"`
	DefaultAuthor           *Author                           `json:"default_author,omitempty"`
	Sections                map[string]PublicationSeries      `json:"sections,omitempty"`
	Episodes                map[string]SubstackEpisodeMapping `json:"episodes,omitempty"`
	Streams                 []string                          `json:"streams,omitempty"`
	SubscriberPeople        map[string]string                 `json:"subscriber_people,omitempty"`
}

type SubstackPostMetadata struct {
	Bylines   []SubstackByline  `json:"bylines"`
	Section   string            `json:"section,omitempty"`
	Series    PublicationSeries `json:"series,omitempty"`
	SourceURL string            `json:"source_url"`
}
type SubstackByline struct {
	ID     string `json:"id,omitempty"`
	Handle string `json:"handle,omitempty"`
	Name   string `json:"name"`
}
type SubstackPlanOverride struct {
	Plan   string `json:"plan"`
	Reason string `json:"reason"`
}

type SubstackImportIssue struct {
	Severity   string `json:"severity"`
	ObjectKind string `json:"object_kind"`
	SourceID   string `json:"source_id,omitempty"`
	Field      string `json:"field,omitempty"`
	Message    string `json:"message"`
}

type SubstackPostImport struct {
	SourceID       string
	SourceFile     string
	SourceURL      string
	SourceChecksum [sha256.Size]byte
	Publication    *Publication
}

type SubstackSubscriberImport struct {
	SourceID         string
	SourceChecksum   [sha256.Size]byte
	Email            string
	PersonID         string
	Subscribed       bool
	ConsentedAt      time.Time
	UnsubscribedAt   *time.Time
	Plan             string
	PaidThrough      *time.Time
	Streams          []string
	SourceSections   []string
	PlanReviewReason string
}

type SubstackImportPlan struct {
	SourcePath         string
	PostsCSV           string
	SubscribersCSV     string
	GeneratedAt        time.Time
	Streams            []string
	PostsSeen          int
	SubscribersSeen    int
	Posts              []SubstackPostImport
	Subscribers        []SubstackSubscriberImport
	Issues             []SubstackImportIssue
	SubscriberTypes    map[string]int
	SubscriberSections map[string]int
	PostsDeferred      int
}

type SubstackImportSummary struct {
	PostsDeferred            int            `json:"posts_deferred"`
	PostsSeen                int            `json:"posts_seen"`
	PostsReady               int            `json:"posts_ready"`
	PublishedPosts           int            `json:"published_posts"`
	DraftPosts               int            `json:"draft_posts"`
	PublicPosts              int            `json:"public_posts"`
	FreeSubscriberPosts      int            `json:"free_subscriber_posts"`
	PaidMemberPosts          int            `json:"paid_member_posts"`
	PodcastEpisodes          int            `json:"podcast_episodes"`
	SubscribersSeen          int            `json:"subscribers_seen"`
	SubscribersReady         int            `json:"subscribers_ready"`
	SubscribedReaders        int            `json:"subscribed_readers"`
	UnsubscribedReaders      int            `json:"unsubscribed_readers"`
	ActivePaidTerms          int            `json:"active_paid_terms"`
	PaidTermsWithIdentity    int            `json:"paid_terms_with_identity"`
	PendingPaidIdentities    int            `json:"pending_paid_identities"`
	ExpiredPaidTerms         int            `json:"expired_paid_terms"`
	Streams                  []string       `json:"streams"`
	SourceSubscriberTypes    map[string]int `json:"source_subscriber_types,omitempty"`
	SourceSubscriberSections map[string]int `json:"source_subscriber_sections,omitempty"`
}

type SubstackImportReport struct {
	PlanDigest     string                `json:"plan_digest"`
	Mode           string                `json:"mode"`
	Source         string                `json:"source"`
	PostsCSV       string                `json:"posts_csv,omitempty"`
	SubscribersCSV string                `json:"subscribers_csv,omitempty"`
	GeneratedAt    time.Time             `json:"generated_at"`
	Blocking       bool                  `json:"blocking"`
	Summary        SubstackImportSummary `json:"summary"`
	Issues         []SubstackImportIssue `json:"issues"`
	Applied        *SubstackImportResult `json:"applied,omitempty"`
}

type SubstackImportResult struct {
	SubscribersMatched        int `json:"subscribers_matched"`
	PostsCreated              int `json:"posts_created"`
	PostsReplayed             int `json:"posts_replayed"`
	SubscribersCreated        int `json:"subscribers_created"`
	SubscribersReplayed       int `json:"subscribers_replayed"`
	LegacyMembershipsRecorded int `json:"legacy_memberships_recorded"`
	LegacyMembershipsResolved int `json:"legacy_memberships_resolved"`
	LegacyMembershipsPending  int `json:"legacy_memberships_pending"`
	LegacyMembershipsExpired  int `json:"legacy_memberships_expired"`
}

func (plan *SubstackImportPlan) Blocking() bool {
	if plan == nil {
		return true
	}
	for _, issue := range plan.Issues {
		if issue.Severity == "error" {
			return true
		}
	}
	return false
}

func (plan *SubstackImportPlan) Report(mode string, applied *SubstackImportResult) SubstackImportReport {
	report := SubstackImportReport{Mode: mode, Applied: applied}
	if plan == nil {
		report.Blocking = true
		return report
	}
	report.Source, report.PostsCSV, report.SubscribersCSV = plan.SourcePath, plan.PostsCSV, plan.SubscribersCSV
	report.GeneratedAt, report.Blocking = plan.GeneratedAt, plan.Blocking()
	report.Issues = append([]SubstackImportIssue(nil), plan.Issues...)
	report.Summary = plan.Summary()
	report.PlanDigest = plan.Digest()
	return report
}

func (plan *SubstackImportPlan) Summary() SubstackImportSummary {
	summary := SubstackImportSummary{PostsSeen: plan.PostsSeen, PostsReady: len(plan.Posts), SubscribersSeen: plan.SubscribersSeen, SubscribersReady: len(plan.Subscribers), Streams: append([]string(nil), plan.Streams...), SourceSubscriberTypes: plan.SubscriberTypes, SourceSubscriberSections: plan.SubscriberSections}
	summary.PostsDeferred = plan.PostsDeferred
	for _, item := range plan.Posts {
		if item.Publication.Status == StatusPublished {
			summary.PublishedPosts++
		} else {
			summary.DraftPosts++
		}
		switch item.Publication.Access {
		case AccessPublic:
			summary.PublicPosts++
		case AccessSubscribers:
			summary.FreeSubscriberPosts++
		case AccessMembers:
			summary.PaidMemberPosts++
		}
		if item.Publication.Kind == KindPodcast {
			summary.PodcastEpisodes++
		}
	}
	for _, item := range plan.Subscribers {
		if item.Subscribed {
			summary.SubscribedReaders++
		} else {
			summary.UnsubscribedReaders++
		}
		if item.PaidThrough == nil {
			continue
		}
		if item.PaidThrough.After(plan.GeneratedAt) {
			summary.ActivePaidTerms++
			if item.PersonID == "" {
				summary.PendingPaidIdentities++
			} else {
				summary.PaidTermsWithIdentity++
			}
		} else {
			summary.ExpiredPaidTerms++
		}
	}
	return summary
}

func BuildSubstackImportPlan(ctx context.Context, sourcePath string, config SubstackImportConfig, now time.Time) (*SubstackImportPlan, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sourcePath = strings.TrimSpace(sourcePath)
	if sourcePath == "" {
		return nil, errors.New("Substack export path is required")
	}
	normalizedConfig, err := normalizeSubstackImportConfig(config)
	if err != nil {
		return nil, err
	}
	archive, err := openSubstackArchive(sourcePath)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	plan := &SubstackImportPlan{SourcePath: sourcePath, GeneratedAt: now.UTC(), Streams: append([]string(nil), normalizedConfig.Streams...)}
	plan.PostsCSV, err = locateArchiveCSV(archive.Names(), []string{"posts.csv"})
	if err != nil {
		plan.addIssue("error", "export", "", "posts.csv", err.Error())
	} else if err := plan.planPosts(ctx, archive, normalizedConfig); err != nil {
		return nil, err
	}
	plan.SubscribersCSV, err = locateArchiveCSV(archive.Names(), []string{"email_list.csv", "subscribers.csv", "emails.csv"})
	if err != nil {
		plan.addIssue("error", "export", "", "subscriber_csv", err.Error())
	} else if err := plan.planSubscribers(ctx, archive, normalizedConfig); err != nil {
		return nil, err
	}
	sort.SliceStable(plan.Issues, func(i, j int) bool {
		left, right := plan.Issues[i], plan.Issues[j]
		return left.Severity+left.ObjectKind+left.SourceID+left.Field < right.Severity+right.ObjectKind+right.SourceID+right.Field
	})
	return plan, nil
}

func normalizeSubstackImportConfig(config SubstackImportConfig) (SubstackImportConfig, error) {
	if config.Phase != "" && config.Phase != "published-articles" {
		return config, errors.New("unsupported import phase")
	}
	for key, streams := range config.SubscriberStreams {
		if !strings.HasPrefix(key, "email-") {
			return config, errors.New("subscriber stream mappings require stable source IDs")
		}
		seen := map[string]bool{}
		for _, stream := range streams {
			if !validNewsletterStream(stream) || seen[stream] {
				return config, errors.New("invalid subscriber stream mapping")
			}
			seen[stream] = true
		}
		sort.Strings(streams)
	}
	for _, override := range config.SubscriberPlanOverrides {
		if !isSubstackPaidTier(override.Plan) || strings.TrimSpace(override.Reason) == "" {
			return config, errors.New("plan overrides require a known paid tier and review reason")
		}
	}
	for source, destination := range config.AssetURLs {
		u, err := url.Parse(destination)
		if strings.TrimSpace(source) == "" || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return config, errors.New("asset mappings require an exact source and public HTTPS destination")
		}
	}
	if config.Sections == nil {
		config.Sections = map[string]PublicationSeries{}
	}
	defaults := map[string]PublicationSeries{"technical-takes": SeriesDeepDives, "live-from-bitcoin": SeriesPodcasts}
	for section, series := range defaults {
		if _, exists := config.Sections[section]; !exists {
			config.Sections[section] = series
		}
	}
	cleanSections := make(map[string]PublicationSeries, len(config.Sections))
	for section, series := range config.Sections {
		section = normalizedImportValue(section)
		if section == "" || !series.Valid() {
			return config, fmt.Errorf("invalid section mapping %q -> %q", section, series)
		}
		cleanSections[section] = series
	}
	config.Sections = cleanSections
	// An import must not silently subscribe readers to every Insider stream.
	seenStreams := make(map[string]bool)
	for index, stream := range config.Streams {
		stream = strings.TrimSpace(stream)
		if !validNewsletterStream(stream) || seenStreams[stream] {
			return config, fmt.Errorf("invalid or duplicate subscriber import stream %q", stream)
		}
		seenStreams[stream], config.Streams[index] = true, stream
	}
	sort.Strings(config.Streams)
	for index := range config.Authors {
		mapping := &config.Authors[index]
		mapping.SubstackID = strings.TrimSpace(mapping.SubstackID)
		mapping.Handle = normalizedImportValue(mapping.Handle)
		mapping.Name = normalizedImportValue(mapping.Name)
		mapping.Author = normalizeImportedAuthor(mapping.Author)
		if mapping.SubstackID == "" && mapping.Handle == "" && mapping.Name == "" {
			return config, errors.New("every author mapping needs a Substack ID, handle, or name")
		}
		if err := validateImportedAuthor(mapping.Author); err != nil {
			return config, fmt.Errorf("invalid author mapping %d: %w", index+1, err)
		}
	}
	if config.DefaultAuthor != nil {
		author := normalizeImportedAuthor(*config.DefaultAuthor)
		if err := validateImportedAuthor(author); err != nil {
			return config, fmt.Errorf("invalid default author: %w", err)
		}
		config.DefaultAuthor = &author
	}
	cleanPeople := make(map[string]string, len(config.SubscriberPeople))
	for email, personID := range config.SubscriberPeople {
		email, personID = normalizeEmail(email), strings.TrimSpace(personID)
		if email == "" || personID == "" {
			return config, errors.New("subscriber_people entries need a valid email and bitcoin++ person ID")
		}
		cleanPeople[email] = personID
	}
	config.SubscriberPeople = cleanPeople
	if config.Episodes == nil {
		config.Episodes = map[string]SubstackEpisodeMapping{}
	}
	return config, nil
}

func normalizeImportedAuthor(author Author) Author {
	author.PersonID = strings.TrimSpace(author.PersonID)
	author.PublicID = strings.TrimSpace(author.PublicID)
	author.Name = strings.TrimSpace(author.Name)
	author.PhotoURL = strings.TrimSpace(author.PhotoURL)
	author.ProfileURL = strings.TrimSpace(author.ProfileURL)
	if author.ProfileURL == "" && author.PublicID != "" {
		author.ProfileURL = "https://btcpp.dev/whois/" + author.PublicID
	}
	return author
}

func validateImportedAuthor(author Author) error {
	if author.validHistoricalByline() {
		return nil
	}
	if author.PersonID == "" || author.Name == "" || author.PublicID == "" || author.ProfileURL == "" {
		return errors.New("bitcoin++ person_id, public_id, name, and profile_url are required")
	}
	return nil
}

func (plan *SubstackImportPlan) planPosts(ctx context.Context, archive substackArchive, config SubstackImportConfig) error {
	contents, err := archive.Read(plan.PostsCSV, maxSubstackCSVBytes)
	if err != nil {
		return fmt.Errorf("read %s: %w", plan.PostsCSV, err)
	}
	rows, err := readImportCSV(contents)
	if err != nil {
		plan.addIssue("error", "export", "", "posts.csv", err.Error())
		return nil
	}
	plan.PostsSeen = len(rows)
	seenSource, seenSlug := make(map[string]bool), make(map[string]bool)
	for index, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if config.Phase == "published-articles" {
			published, known := parseImportPublished(row, importField(row, "postdate", "publishedat", "publicationdate") != "")
			kind, supported := substackContentKind(importField(row, "type", "posttype"))
			if known && supported && (!published || kind != KindArticle) {
				plan.PostsDeferred++
				continue
			}
		}
		sourceID := importField(row, "postid", "id")
		if sourceID == "" {
			sourceID = fmt.Sprintf("row-%d", index+2)
			plan.addIssue("error", "post", sourceID, "post_id", "post row has no stable post ID")
			continue
		}
		// Full exports use "123.original-slug" as post_id, unlike the
		// separate numeric ID and slug columns in other export variants.
		if id, slug, ok := splitSubstackPostID(sourceID); ok {
			sourceID = id
			if explicit := importField(row, "slug"); explicit != "" && explicit != slug {
				plan.addIssue("error", "post", sourceID, "slug", "slug column conflicts with the slug in post_id")
				continue
			}
			row["slug"] = slug
		}
		if seenSource[sourceID] {
			plan.addIssue("error", "post", sourceID, "post_id", "duplicate post ID")
			continue
		}
		seenSource[sourceID] = true
		if reason, ok := config.DeferredPosts[sourceID]; ok {
			if strings.TrimSpace(reason) == "" {
				plan.addIssue("error", "post", sourceID, "deferred", "deferring a post requires a review reason")
			} else {
				plan.PostsDeferred++
				plan.addIssue("warning", "post", sourceID, "deferred", reason)
			}
			continue
		}
		if metadata, ok := config.PostMetadata[sourceID]; ok {
			if metadata.SourceURL == "" || len(metadata.Bylines) == 0 {
				plan.addIssue("error", "post", sourceID, "bylines", "recovered bylines require source evidence")
				continue
			}
			encoded, _ := json.Marshal(metadata.Bylines)
			row["publishedbylines"] = string(encoded)
			if metadata.Section != "" {
				row["section"] = metadata.Section
			}
		}
		publication, sourceFile, issues := buildSubstackPublication(archive, row, sourceID, config)
		plan.Issues = append(plan.Issues, issues...)
		if publication == nil {
			continue
		}
		if metadata := config.PostMetadata[sourceID]; metadata.Series != "" {
			if !metadata.Series.Valid() {
				plan.addIssue("error", "post", sourceID, "series", "invalid reviewed series")
				continue
			}
			publication.Series = metadata.Series
			publication.EmailStreams = nil
			if stream := metadata.Series.NewsletterStream(); stream != "" {
				publication.EmailStreams = []string{stream}
			}
		}
		if seenSlug[publication.Slug] {
			plan.addIssue("error", "post", sourceID, "slug", "duplicate post slug "+publication.Slug)
			continue
		}
		seenSlug[publication.Slug] = true
		if err := publication.Validate(); err != nil {
			plan.addIssue("error", "post", sourceID, "publication", err.Error())
			continue
		}
		checksum, err := importChecksum(struct {
			SourceID    string
			SourceFile  string
			SourceURL   string
			Publication *Publication
		}{sourceID, sourceFile, config.PostMetadata[sourceID].SourceURL, publication})
		if err != nil {
			return err
		}
		plan.Posts = append(plan.Posts, SubstackPostImport{SourceID: sourceID, SourceFile: sourceFile, SourceURL: config.PostMetadata[sourceID].SourceURL, SourceChecksum: checksum, Publication: publication})
	}
	return nil
}

func buildSubstackPublication(archive substackArchive, row importCSVRow, sourceID string, config SubstackImportConfig) (*Publication, string, []SubstackImportIssue) {
	var issues []SubstackImportIssue
	issue := func(severity, field, message string) {
		issues = append(issues, SubstackImportIssue{Severity: severity, ObjectKind: "post", SourceID: sourceID, Field: field, Message: message})
	}
	title, slug := strings.TrimSpace(importField(row, "title")), strings.TrimSpace(importField(row, "slug"))
	if title == "" {
		issue("error", "title", "post title is empty")
	}
	if slug == "" {
		issue("error", "slug", "post slug is empty")
	}
	kind, ok := substackContentKind(importField(row, "type", "posttype"))
	if !ok {
		issue("error", "type", "unsupported Substack post type "+strconv.Quote(importField(row, "type", "posttype")))
	}
	access, accessReason, ok := substackAccess(importField(row, "audience"))
	if !ok {
		issue("error", "audience", "unsupported or missing Substack audience "+strconv.Quote(importField(row, "audience")))
	}
	publishedAt, publishedTimeErr := parseOptionalImportTime(importField(row, "postdate", "publishedat", "publicationdate"))
	if publishedTimeErr != nil {
		issue("error", "post_date", publishedTimeErr.Error())
	}
	published, publishKnown := parseImportPublished(row, publishedAt != nil)
	if !publishKnown {
		issue("error", "is_published", "cannot determine whether the post is published or a draft")
	}
	if published && publishedAt == nil {
		issue("error", "post_date", "published post has no publication time")
	}
	section := normalizedImportValue(importField(row, "sectionslug", "section"))
	series, mapped := config.Sections[section]
	if !mapped {
		if kind == KindPodcast {
			series = SeriesPodcasts
		} else {
			series = SeriesArticles
		}
		if section != "" {
			issue("warning", "section_slug", "unmapped section "+strconv.Quote(section)+" was assigned to "+series.Label())
		}
	}
	authors, authorIssues := resolveSubstackAuthors(row, sourceID, config)
	issues = append(issues, authorIssues...)
	bodyHTML := strings.TrimSpace(importField(row, "bodyhtml", "html"))
	sourceFile := planPostHTMLFile(archive.Names(), sourceID, slug)
	if bodyHTML == "" && sourceFile != "" {
		contents, err := archive.Read(sourceFile, maxSubstackHTMLBytes)
		if err != nil {
			issue("error", "body_html", fmt.Sprintf("read %s: %v", sourceFile, err))
		} else {
			bodyHTML = string(contents)
		}
	}
	if bodyHTML == "" {
		issue("error", "body_html", "no HTML body column or uniquely matching exported HTML file was found")
	}
	markdown := ""
	if bodyHTML != "" {
		missingImage := strings.Contains(bodyHTML, `src="/img/missing-image.png"`)
		if missingImage {
			issue("warning", "image", "an image was already missing in the Substack export; its placeholder is retained as a text note")
		}
		if len(config.AssetURLs) > 0 || missingImage {
			var err error
			bodyHTML, err = rewriteSubstackAssets(bodyHTML, config.AssetURLs)
			if err != nil {
				issue("error", "assets", "could not rewrite reviewed image URLs")
			}
		}
		converted, err := htmltomarkdown.ConvertString(bodyHTML)
		if err != nil {
			issue("error", "body_html", "convert exported HTML to Markdown: "+err.Error())
		} else {
			markdown = strings.TrimSpace(converted)
		}
	}
	if markdown == "" {
		issue("error", "markdown", "converted article body is empty")
	}
	status := StatusDraft
	if published {
		status = StatusPublished
	}
	publication := &Publication{
		Slug: slug, Kind: kind, Status: status, Access: access, Series: series,
		AccessReason: accessReason, Title: title, Dek: strings.TrimSpace(importField(row, "subtitle", "description")),
		Markdown: markdown, HTML: string(RenderMarkdown(markdown)), CoverURL: strings.TrimSpace(importField(row, "coverimage", "coverurl")),
		CoverAlt: "Cover image for " + title, Tags: parseImportTags(importField(row, "posttags", "tags")), Authors: authors,
		PublishedAt: publishedAt, Destinations: []Destination{DestinationWeb},
	}
	if replacement, ok := config.AssetURLs[publication.CoverURL]; ok {
		publication.CoverURL = replacement
	}
	if stream := series.NewsletterStream(); stream != "" {
		publication.EmailStreams = []string{stream}
	}
	if kind == KindPodcast {
		publication.Destinations = append(publication.Destinations, DestinationPodcast)
		episode := config.Episodes[sourceID]
		if episode.GUID == "" {
			episode = config.Episodes[slug]
		}
		publication.PodcastGUID = firstImportValue(episode.GUID, importField(row, "podcastguid", "guid"))
		mediaURL := firstImportValue(episode.URL, importField(row, "podcasturl", "audiourl", "enclosureurl"))
		mediaType := firstImportValue(episode.MIMEType, importField(row, "podcastmimetype", "mimetype", "enclosuretype"))
		if mediaType == "" {
			mediaType = mime.TypeByExtension(strings.ToLower(filepath.Ext(mediaURL)))
		}
		if mediaType == "" && strings.HasSuffix(strings.ToLower(mediaURL), ".mp3") {
			mediaType = "audio/mpeg"
		}
		mediaBytes := episode.Bytes
		if mediaBytes == 0 {
			mediaBytes, _ = strconv.ParseInt(strings.TrimSpace(importField(row, "podcastfilesize", "primaryfilesize", "enclosurelength")), 10, 64)
		}
		duration := time.Duration(episode.DurationSeconds) * time.Second
		if duration == 0 {
			duration = parseImportDuration(importField(row, "podcastduration", "duration"))
		}
		publication.Media = &Media{URL: mediaURL, MIMEType: mediaType, Bytes: mediaBytes, Duration: duration}
		if err := publication.podcastMediaError(); err != nil {
			issue("error", "podcast_media", err.Error())
		}
		if strings.TrimSpace(publication.PodcastGUID) == "" {
			issue("error", "podcast_guid", "podcast GUID is missing; copy the exact GUID from the existing podcast feed into the episode mapping")
		}
	}
	for _, candidate := range issues {
		if candidate.Severity == "error" {
			return nil, sourceFile, issues
		}
	}
	return publication, sourceFile, issues
}

func (plan *SubstackImportPlan) planSubscribers(ctx context.Context, archive substackArchive, config SubstackImportConfig) error {
	contents, err := archive.Read(plan.SubscribersCSV, maxSubstackCSVBytes)
	if err != nil {
		return fmt.Errorf("read %s: %w", plan.SubscribersCSV, err)
	}
	rows, err := readImportCSV(contents)
	if err != nil {
		plan.addIssue("error", "export", "", "subscriber_csv", err.Error())
		return nil
	}
	plan.SubscribersSeen = len(rows)
	plan.SubscriberTypes, plan.SubscriberSections = map[string]int{}, map[string]int{}
	if len(rows) > 0 && len(config.Streams) == 0 && config.SubscriberStreams == nil {
		plan.addIssue("error", "export", "", "streams", "no destination newsletter streams were explicitly selected; none were inferred")
	}
	seenSource, seenEmail := make(map[string]bool), make(map[string]bool)
	for index, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		plan.SubscriberTypes[importField(row, "type", "subscriptiontype", "tier", "plan")]++
		if sections := importField(row, "sections"); sections != "" {
			plan.SubscriberSections[sections]++
		}
		email := normalizeEmail(importField(row, "email", "emailaddress"))
		sourceID := strings.TrimSpace(importField(row, "subscriberid", "subscriptionid", "id"))
		if sourceID == "" && email != "" {
			digest := sha256.Sum256([]byte(email))
			sourceID = "email-" + hex.EncodeToString(digest[:16])
		}
		if sourceID == "" {
			sourceID = fmt.Sprintf("row-%d", index+2)
		}
		valid := true
		if email == "" {
			plan.addIssue("error", "subscriber", sourceID, "email", "subscriber row has no valid email address")
			valid = false
		}
		if seenSource[sourceID] {
			plan.addIssue("error", "subscriber", sourceID, "source_id", "duplicate subscriber source ID")
			valid = false
		}
		if seenEmail[email] {
			plan.addIssue("error", "subscriber", sourceID, "email", "duplicate subscriber email in export")
			valid = false
		}
		seenSource[sourceID], seenEmail[email] = true, true
		subscribed, known := classifySubstackConsent(row)
		if !known {
			plan.addIssue("error", "subscriber", sourceID, "status", "unknown subscription status; no consent was inferred")
			valid = false
		}
		consentedAt, timeErr := parseOptionalImportTime(importField(row, "subscriptioncreatedat", "subscribedat", "createdat", "startdate"))
		if timeErr != nil {
			plan.addIssue("error", "subscriber", sourceID, "subscribed_at", timeErr.Error())
			valid = false
		}
		if consentedAt == nil {
			value := plan.GeneratedAt
			consentedAt = &value
			plan.addIssue("warning", "subscriber", sourceID, "subscribed_at", "source timestamp is missing; import time will be recorded explicitly")
		}
		unsubscribedAt, timeErr := parseOptionalImportTime(importField(row, "unsubscribedat", "canceledat"))
		if timeErr != nil {
			plan.addIssue("error", "subscriber", sourceID, "unsubscribed_at", timeErr.Error())
			valid = false
		}
		if known && !subscribed && unsubscribedAt == nil {
			value := plan.GeneratedAt
			unsubscribedAt = &value
			plan.addIssue("warning", "subscriber", sourceID, "unsubscribed_at", "opt-out timestamp is missing; import time will be recorded explicitly")
		}
		planName := normalizedImportValue(importField(row, "plan", "tier", "subscriptiontype", "type"))
		planReason := ""
		if override, ok := config.SubscriberPlanOverrides[sourceID]; ok {
			planName = normalizedImportValue(override.Plan)
			planReason = override.Reason
		}
		paidTier := isSubstackPaidTier(planName)
		paidThrough, timeErr := parseOptionalImportTime(importField(row, "paidthrough", "subscriptionexpiresat", "expiresat", "currentperiodend", "renewalat", "expirationdate", "expiry"))
		if timeErr != nil {
			plan.addIssue("error", "subscriber", sourceID, "paid_through", timeErr.Error())
			valid = false
		}
		// active_subscription describes a paid/comp term, not email consent.
		// Unknown active plans must be reviewed instead of becoming free rows.
		if value := importField(row, "activesubscription"); value != "" {
			active, err := strconv.ParseBool(value)
			if err != nil {
				plan.addIssue("error", "subscriber", sourceID, "active_subscription", "invalid active_subscription boolean")
				valid = false
			} else if active && !paidTier {
				plan.addIssue("error", "subscriber", sourceID, "plan", "active subscription has an unrecognized plan; review its membership entitlement")
				valid = false
			} else if !active && planName == "other" && paidThrough == nil {
				planName = "free"
			}
		}
		if paidTier && paidThrough == nil {
			plan.addIssue("error", "subscriber", sourceID, "paid_through", "paid/founding/complimentary row has no paid-through date; no membership grant will be inferred")
			valid = false
		}
		if !valid {
			continue
		}
		item := SubstackSubscriberImport{SourceID: sourceID, Email: email, PersonID: config.SubscriberPeople[email], Subscribed: subscribed, ConsentedAt: consentedAt.UTC(), UnsubscribedAt: unsubscribedAt, Plan: planName}
		item.Streams = append([]string{}, config.Streams...)
		if config.SubscriberStreams != nil {
			streams, exists := config.SubscriberStreams[sourceID]
			if !exists {
				plan.addIssue("error", "subscriber", sourceID, "streams", "subscriber has no explicit newsletter mapping (use an empty list to leave unselected)")
				continue
			}
			item.Streams = append([]string{}, streams...)
		}
		item.PlanReviewReason = planReason
		item.SourceSections = append([]string{}, config.SubscriberSections[sourceID]...)
		sort.Strings(item.SourceSections)
		if paidTier {
			item.PaidThrough = paidThrough
		}
		checksum, err := importChecksum(item)
		if err != nil {
			return err
		}
		item.SourceChecksum = checksum
		plan.Subscribers = append(plan.Subscribers, item)
	}
	if len(plan.SubscriberSections) > 0 && config.SubscriberStreams == nil {
		plan.addIssue("error", "export", "", "sections", "per-reader Substack section choices need an explicit migration mapping; a single stream list cannot preserve them")
	}
	return nil
}

// Rewrites only exact, reviewed asset references, never prose or ordinary links.
// Network transfers happen separately; source validation remains offline.
func rewriteSubstackAssets(source string, replacements map[string]string) (string, error) {
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return "", err
	}
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Data == "img" {
				for _, a := range n.Attr {
					if a.Key == "src" && a.Val == "/img/missing-image.png" {
						n.Type, n.Data, n.Attr = html.TextNode, "[Image unavailable in the original Substack export.]", nil
						return
					}
				}
			}
			for i, a := range n.Attr {
				if (n.Data == "img" && a.Key == "src") || (n.Data == "a" && a.Key == "href") {
					if replacement, ok := replacements[a.Val]; ok {
						n.Attr[i].Val = replacement
					}
				}
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(doc)
	var output strings.Builder
	err = html.Render(&output, doc)
	return output.String(), err
}

func (plan *SubstackImportPlan) addIssue(severity, kind, sourceID, field, message string) {
	plan.Issues = append(plan.Issues, SubstackImportIssue{Severity: severity, ObjectKind: kind, SourceID: sourceID, Field: field, Message: message})
}

type importCSVRow map[string]string

func readImportCSV(contents []byte) ([]importCSVRow, error) {
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(contents), "\ufeff")))
	reader.FieldsPerRecord = -1
	reader.ReuseRecord = false
	headers, err := reader.Read()
	if err != nil {
		return nil, err
	}
	normalized := make([]string, len(headers))
	seen := make(map[string]bool)
	for index, header := range headers {
		normalized[index] = normalizeImportHeader(header)
		if normalized[index] == "" || seen[normalized[index]] {
			return nil, fmt.Errorf("empty or duplicate normalized CSV header %q", header)
		}
		seen[normalized[index]] = true
	}
	var rows []importCSVRow
	for line := 2; ; line++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("CSV row %d: %w", line, err)
		}
		if len(record) > len(normalized) {
			return nil, fmt.Errorf("CSV row %d has %d fields for %d headers", line, len(record), len(normalized))
		}
		row := make(importCSVRow, len(record))
		for index, value := range record {
			row[normalized[index]] = strings.TrimSpace(value)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func normalizeImportHeader(value string) string {
	var output strings.Builder
	for _, character := range strings.ToLower(strings.TrimSpace(value)) {
		if character >= 'a' && character <= 'z' || character >= '0' && character <= '9' {
			output.WriteRune(character)
		}
	}
	return output.String()
}

func normalizedImportValue(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer(" ", "-", "_", "-", "/", "-").Replace(value)
	return strings.Trim(value, "-")
}

func importField(row importCSVRow, aliases ...string) string {
	for _, alias := range aliases {
		if value := strings.TrimSpace(row[normalizeImportHeader(alias)]); value != "" {
			return value
		}
	}
	return ""
}

func firstImportValue(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func substackContentKind(value string) (ContentKind, bool) {
	switch normalizedImportValue(value) {
	case "newsletter", "article", "essay":
		return KindArticle, true
	case "post", "thread", "note":
		return KindPost, true
	case "podcast", "audio":
		return KindPodcast, true
	case "video":
		return KindVideo, true
	default:
		return "", false
	}
}

func substackAccess(value string) (AccessLevel, string, bool) {
	switch normalizedImportValue(value) {
	case "everyone", "public":
		return AccessPublic, "This post was public on Substack; migration keeps the existing URL open for everyone.", true
	case "free", "subscribers", "free-subscribers", "free-signup-required":
		return AccessSubscribers, "This post required a free Substack subscription; migration preserves that reader boundary.", true
	case "paid", "only-paid", "paid-subscribers", "founding", "founding-members":
		return AccessMembers, "This post was limited to paid Substack readers; migration preserves that member boundary.", true
	default:
		return "", "", false
	}
}

func parseImportPublished(row importCSVRow, hasPublishedAt bool) (bool, bool) {
	if value := normalizedImportValue(importField(row, "ispublished", "published")); value != "" {
		switch value {
		case "true", "1", "yes", "published":
			return true, true
		case "false", "0", "no", "draft":
			return false, true
		default:
			return false, false
		}
	}
	if status := normalizedImportValue(importField(row, "status", "poststatus")); status != "" {
		switch status {
		case "published", "sent":
			return true, true
		case "draft", "unpublished":
			return false, true
		default:
			return false, false
		}
	}
	return hasPublishedAt, hasPublishedAt
}

func resolveSubstackAuthors(row importCSVRow, sourceID string, config SubstackImportConfig) ([]Author, []SubstackImportIssue) {
	type candidate struct{ ID, Handle, Name string }
	var candidates []candidate
	raw := importField(row, "publishedbylines", "bylines", "authors")
	if strings.HasPrefix(strings.TrimSpace(raw), "[") {
		var objects []map[string]any
		if err := json.Unmarshal([]byte(raw), &objects); err == nil {
			for _, object := range objects {
				candidates = append(candidates, candidate{ID: fmt.Sprint(object["id"]), Handle: fmt.Sprint(object["handle"]), Name: fmt.Sprint(object["name"])})
			}
		}
	}
	if len(candidates) == 0 {
		id, handle, name := importField(row, "authorid"), importField(row, "authorhandle", "handle"), importField(row, "authorname", "author")
		if id != "" || handle != "" || name != "" {
			candidates = append(candidates, candidate{ID: id, Handle: handle, Name: name})
		}
	}
	if len(candidates) == 0 {
		if config.DefaultAuthor != nil {
			return []Author{*config.DefaultAuthor}, nil
		}
		return nil, []SubstackImportIssue{{Severity: "error", ObjectKind: "post", SourceID: sourceID, Field: "bylines", Message: "post has no byline and no explicit default_author mapping"}}
	}
	var authors []Author
	seen := make(map[string]bool)
	var issues []SubstackImportIssue
	for _, candidate := range candidates {
		candidate.ID = strings.TrimSpace(candidate.ID)
		candidate.Handle, candidate.Name = normalizedImportValue(candidate.Handle), normalizedImportValue(candidate.Name)
		var matched *Author
		for _, mapping := range config.Authors {
			if candidate.ID != "" && mapping.SubstackID == candidate.ID || candidate.Handle != "" && mapping.Handle == candidate.Handle || candidate.Name != "" && mapping.Name == candidate.Name {
				author := mapping.Author
				matched = &author
				break
			}
		}
		if matched == nil {
			issues = append(issues, SubstackImportIssue{Severity: "error", ObjectKind: "post", SourceID: sourceID, Field: "bylines", Message: fmt.Sprintf("no bitcoin++ author mapping for Substack byline id=%q handle=%q name=%q", candidate.ID, candidate.Handle, candidate.Name)})
			continue
		}
		if !seen[matched.PersonID] {
			seen[matched.PersonID] = true
			authors = append(authors, *matched)
		}
	}
	return authors, issues
}

func parseImportTags(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var values []any
	if strings.HasPrefix(raw, "[") && json.Unmarshal([]byte(raw), &values) == nil {
		var tags []string
		for _, value := range values {
			switch typed := value.(type) {
			case string:
				tags = append(tags, strings.TrimSpace(typed))
			case map[string]any:
				tags = append(tags, strings.TrimSpace(fmt.Sprint(typed["name"])))
			}
		}
		return uniqueImportStrings(tags)
	}
	return uniqueImportStrings(strings.Split(raw, ","))
}

func uniqueImportStrings(values []string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[strings.ToLower(value)] {
			seen[strings.ToLower(value)] = true
			result = append(result, value)
		}
	}
	return result
}

func classifySubstackConsent(row importCSVRow) (bool, bool) {
	if importField(row, "unsubscribedat") != "" {
		return false, true
	}
	// An explicit email opt-out overrides subscription/billing state.
	emailDisabled := importField(row, "emaildisabled")
	if emailDisabled != "" {
		disabled, err := strconv.ParseBool(emailDisabled)
		if err != nil {
			return false, false
		}
		if disabled {
			return false, true
		}
	}
	status := normalizedImportValue(importField(row, "subscriptionstatus", "status"))
	if status == "" {
		status = normalizedImportValue(importField(row, "type", "subscriptiontype"))
	}
	switch status {
	case "active", "subscribed", "free", "paid", "founding", "founding-member", "comp", "complimentary", "canceled", "cancelled", "past-due", "monthly-subscriber", "yearly-subscriber":
		return true, true
	case "unsubscribed", "not-subscribed", "bounced", "complained", "spam", "suppressed", "deleted":
		return false, true
	default:
		if status == "" && emailDisabled != "" {
			return true, true
		}
		return false, false
	}
}

func isSubstackPaidTier(value string) bool {
	switch normalizedImportValue(value) {
	case "paid", "founding", "founding-member", "founding-members", "comp", "complimentary", "monthly", "yearly", "monthly-subscriber", "yearly-subscriber":
		return true
	default:
		return false
	}
}

func parseOptionalImportTime(value string) (*time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "null") {
		return nil, nil
	}
	formats := []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05-07", "2006-01-02 15:04:05", "2006-01-02"}
	for _, format := range formats {
		if parsed, err := time.Parse(format, value); err == nil {
			parsed = parsed.UTC()
			return &parsed, nil
		}
	}
	if unix, err := strconv.ParseInt(value, 10, 64); err == nil {
		if unix > 1_000_000_000_000 {
			unix /= 1000
		}
		parsed := time.Unix(unix, 0).UTC()
		return &parsed, nil
	}
	return nil, fmt.Errorf("unsupported timestamp %q", value)
}

func parseImportDuration(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}
	var total int64
	for _, part := range parts {
		number, err := strconv.ParseInt(part, 10, 64)
		if err != nil || number < 0 || number > 59 {
			return 0
		}
		total = total*60 + number
	}
	return time.Duration(total) * time.Second
}

func importChecksum(value any) ([sha256.Size]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(encoded), nil
}

func planPostHTMLFile(names []string, sourceID, slug string) string {
	type match struct {
		name  string
		score int
	}
	var matches []match
	for _, name := range names {
		if !strings.EqualFold(filepath.Ext(name), ".html") && !strings.EqualFold(filepath.Ext(name), ".htm") {
			continue
		}
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(name)), strings.ToLower(filepath.Ext(name)))
		score := 0
		switch {
		case base == strings.ToLower(sourceID):
			score = 100
		case slug != "" && base == strings.ToLower(sourceID+"."+slug):
			score = 100
		case slug != "" && base == strings.ToLower(slug):
			score = 90
		case slug == "" && strings.HasPrefix(base, strings.ToLower(sourceID)+"."):
			score = 70
		}
		if score > 0 {
			matches = append(matches, match{name, score})
		}
	}
	if len(matches) == 0 {
		return ""
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	if len(matches) > 1 && matches[0].score == matches[1].score {
		return ""
	}
	return matches[0].name
}

func splitSubstackPostID(value string) (string, string, bool) {
	id, slug, found := strings.Cut(value, ".")
	if !found || id == "" || slug == "" {
		return "", "", false
	}
	for _, digit := range id {
		if digit < '0' || digit > '9' {
			return "", "", false
		}
	}
	return id, slug, true
}

func locateArchiveCSV(names, accepted []string) (string, error) {
	var matches []string
	for _, name := range names {
		base := strings.ToLower(filepath.Base(name))
		for _, candidate := range accepted {
			if base == candidate || candidate == "subscribers.csv" && strings.HasPrefix(base, "subscriber-export-") && strings.HasSuffix(base, ".csv") || candidate == "email_list.csv" && strings.HasPrefix(base, "email_list.") && strings.HasSuffix(base, ".csv") {
				matches = append(matches, name)
			}
		}
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("none of %s was found in the export", strings.Join(accepted, ", "))
	}
	if len(matches) > 1 {
		return "", fmt.Errorf("multiple matching CSV files found: %s", strings.Join(matches, ", "))
	}
	return matches[0], nil
}

type substackArchive interface {
	Names() []string
	Read(string, int64) ([]byte, error)
	Close() error
}

type directorySubstackArchive struct {
	root  string
	names []string
}

func (archive *directorySubstackArchive) Names() []string {
	return append([]string(nil), archive.names...)
}
func (archive *directorySubstackArchive) Read(name string, maximum int64) ([]byte, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, errors.New("unsafe export path")
	}
	path := filepath.Join(archive.root, clean)
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readImportFile(file, maximum)
}
func (archive *directorySubstackArchive) Close() error { return nil }

type zipSubstackArchive struct {
	reader *zip.ReadCloser
	files  map[string]*zip.File
	names  []string
}

func (archive *zipSubstackArchive) Names() []string { return append([]string(nil), archive.names...) }
func (archive *zipSubstackArchive) Read(name string, maximum int64) ([]byte, error) {
	file := archive.files[name]
	if file == nil || file.FileInfo().IsDir() || file.FileInfo().Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("export file is missing or unsafe")
	}
	if file.UncompressedSize64 > uint64(maximum) {
		return nil, fmt.Errorf("export file exceeds %d bytes", maximum)
	}
	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return readImportFile(reader, maximum)
}
func (archive *zipSubstackArchive) Close() error { return archive.reader.Close() }

func openSubstackArchive(path string) (substackArchive, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		archive := &directorySubstackArchive{root: path}
		err := filepath.WalkDir(path, func(candidate string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				return nil
			}
			relative, err := filepath.Rel(path, candidate)
			if err != nil {
				return err
			}
			archive.names = append(archive.names, filepath.ToSlash(relative))
			return nil
		})
		if err != nil {
			return nil, err
		}
		sort.Strings(archive.names)
		return archive, nil
	}
	if strings.EqualFold(filepath.Ext(path), ".csv") {
		return &directorySubstackArchive{root: filepath.Dir(path), names: []string{filepath.Base(path)}}, nil
	}
	reader, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open Substack export zip: %w", err)
	}
	archive := &zipSubstackArchive{reader: reader, files: make(map[string]*zip.File)}
	for _, file := range reader.File {
		name := filepath.ToSlash(filepath.Clean(file.Name))
		if name == "." || strings.HasPrefix(name, "../") || filepath.IsAbs(name) || archive.files[name] != nil {
			reader.Close()
			return nil, fmt.Errorf("unsafe or duplicate zip entry %q", file.Name)
		}
		archive.files[name], archive.names = file, append(archive.names, name)
	}
	sort.Strings(archive.names)
	return archive, nil
}

func readImportFile(reader io.Reader, maximum int64) ([]byte, error) {
	contents, err := io.ReadAll(io.LimitReader(reader, maximum+1))
	if err != nil {
		return nil, err
	}
	if int64(len(contents)) > maximum {
		return nil, fmt.Errorf("export file exceeds %d bytes", maximum)
	}
	return contents, nil
}
