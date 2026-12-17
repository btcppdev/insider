package insider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type ContentKind string

const (
	KindArticle ContentKind = "article"
	KindPost    ContentKind = "post"
	KindPodcast ContentKind = "podcast"
	KindVideo   ContentKind = "video"
	// KindDigest is a generated email campaign, never a public archive entry.
	KindDigest ContentKind = "digest"
)

type PublicationStatus string

const (
	StatusDraft     PublicationStatus = "draft"
	StatusReview    PublicationStatus = "in_review"
	StatusScheduled PublicationStatus = "scheduled"
	StatusPublished PublicationStatus = "published"
)

type AccessLevel string

const (
	AccessPublic      AccessLevel = "public"
	AccessSubscribers AccessLevel = "subscribers"
	AccessMembers     AccessLevel = "members"
)

type PublicationSeries string

const (
	SeriesArticles          PublicationSeries = "articles"
	SeriesLastWeekInBitcoin PublicationSeries = "last-week-in-bitcoin"
	SeriesBitcoinCore       PublicationSeries = "bitcoin-core"
	SeriesDeepDives         PublicationSeries = "deep-dives"
	SeriesInterviews        PublicationSeries = "interviews"
	SeriesPodcasts          PublicationSeries = "podcasts"
	SeriesFridayShow        PublicationSeries = "friday-show"
)

type Author struct {
	PersonID   string
	PublicID   string
	Name       string
	PhotoURL   string
	ProfileURL string
	// LegacyID preserves an imported credit without manufacturing an account.
	// It never grants editorial permissions or identifies a payment recipient.
	LegacyID string `json:",omitempty"`
}

func (a Author) validHistoricalByline() bool {
	if a.PersonID != "" || a.PublicID != "" || strings.TrimSpace(a.Name) == "" || !strings.HasPrefix(a.LegacyID, "substack:") || len(a.LegacyID) <= len("substack:") || len(a.LegacyID) > 200 {
		return false
	}
	if a.ProfileURL == "" {
		return true
	}
	u, err := url.Parse(a.ProfileURL)
	return err == nil && u.Scheme == "https" && u.Host == "substack.com" && strings.HasPrefix(u.Path, "/@") && u.User == nil
}

func (p *Publication) hasLinkedAuthors() bool {
	if p == nil || len(p.Authors) == 0 {
		return false
	}
	for _, a := range p.Authors {
		if strings.TrimSpace(a.PersonID) == "" {
			return false
		}
	}
	return true
}

// PublicAccessCredit is the public bitcoin++ identity attached to a
// reader-funded release. Payment and settlement evidence live in shared
// commerce; this is the deliberately public, presentation-safe snapshot.
type PublicAccessCredit struct {
	PersonID   string `json:"person_id"`
	PublicID   string `json:"public_id,omitempty"`
	Name       string `json:"name"`
	ProfileURL string `json:"profile_url,omitempty"`
}

type Media struct {
	URL      string
	MIMEType string
	Bytes    int64
	Duration time.Duration
}

type Publication struct {
	ID                           string
	Slug                         string
	Kind                         ContentKind
	Status                       PublicationStatus
	Access                       AccessLevel
	Series                       PublicationSeries
	AccessReason                 string
	PublicAccessCredit           *PublicAccessCredit
	PublicAccessCredits          []PublicAccessCredit
	PublicAccessContributorCount int
	Title                        string
	Dek                          string
	Markdown                     string
	HTML                         string
	CoverURL                     string
	CoverAlt                     string
	Tags                         []string
	Authors                      []Author
	Contributors                 []Author     `json:"-"`
	PendingRevision              *Publication `json:"-"`
	RevisionAuthor               string       `json:"-"`
	RevisionAuthorID             string       `json:"-"`
	ReviewNote                   string       `json:"ReviewNote,omitempty"`
	Media                        *Media
	PodcastGUID                  string
	Podcast                      PodcastEpisode
	CreatedAt                    time.Time
	UpdatedAt                    time.Time
	PublishAt                    *time.Time
	PublishedAt                  *time.Time
	PublicAt                     *time.Time
	Destinations                 []Destination
	XFormat                      string // "post" (or legacy empty) or "article".
	XCoverPosition               string // Empty/center, top, bottom, left, or right.
	NostrApprovalRequired        bool   `json:"-"`
	EmailStreams                 []string
	EmailSubject                 string
	EmailPreview                 string
	EmailSendAt                  *time.Time
	DigestLinks                  map[string]string `json:"-"`
	PermanentPaywallAcknowledged bool              `json:"-"`
}

func (p *Publication) Validate() error {
	if p == nil {
		return errors.New("publication is required")
	}
	if strings.TrimSpace(p.Title) == "" {
		return errors.New("title is required")
	}
	if p.XFormat != "" && p.XFormat != "post" && p.XFormat != "article" {
		return errors.New("X format must be post or article")
	}
	if !validXCoverPosition(p.XCoverPosition) {
		return errors.New("social header crop must be center, top, bottom, left, or right")
	}
	if strings.TrimSpace(p.Slug) == "" {
		return errors.New("slug is required")
	}
	if p.Kind != KindArticle && p.Kind != KindPost && p.Kind != KindPodcast && p.Kind != KindVideo && p.Kind != KindDigest {
		return fmt.Errorf("unsupported content kind %q", p.Kind)
	}
	if p.Kind == KindDigest {
		if p.Status != StatusPublished || p.Access != AccessPublic || len(p.Destinations) != 1 || p.Destinations[0] != DestinationEmail || len(p.EmailStreams) != 1 {
			return errors.New("weekly digests must be finalized email-only campaigns")
		}
		if err := validateRecipientSelection(p.EmailStreams, DeliveryWeeklyDigest); err != nil {
			return err
		}
	}
	if p.Access != AccessPublic && p.Access != AccessSubscribers && p.Access != AccessMembers {
		return fmt.Errorf("unsupported access level %q", p.Access)
	}
	if p.PublicAccessCredit != nil {
		if strings.TrimSpace(p.PublicAccessCredit.PersonID) == "" {
			return errors.New("public access credit requires a bitcoin++ person ID")
		}
		if strings.TrimSpace(p.PublicAccessCredit.Name) == "" {
			return errors.New("public access credit requires a display name")
		}
	}
	for _, credit := range p.PublicAccessCredits {
		if strings.TrimSpace(credit.PersonID) == "" {
			return errors.New("public access credits require bitcoin++ person IDs")
		}
		if strings.TrimSpace(credit.Name) == "" {
			return errors.New("public access credits require display names")
		}
	}
	if p.PublicAccessContributorCount < len(p.PublicAccessCredits) {
		return errors.New("public access contributor count cannot be smaller than named credits")
	}
	previewBreaks := strings.Count(p.Markdown, EditorPreviewBreak)
	if previewBreaks > 1 {
		return errors.New("use only one reader preview break")
	}
	if previewBreaks == 1 && !HasEditorPreviewBreak(p.Markdown) {
		return errors.New("the reader preview break needs story text before and after it")
	}
	if !p.Series.Valid() {
		return fmt.Errorf("unsupported publication series %q", p.Series)
	}
	if len(p.Authors) == 0 || (strings.TrimSpace(p.Authors[0].PersonID) == "" && !p.Authors[0].validHistoricalByline()) {
		return errors.New("at least one bitcoin++ author is required")
	}
	if p.Kind == KindPodcast {
		if p.Media != nil || (p.Status != StatusDraft && p.Status != StatusReview) {
			if err := p.podcastMediaError(); err != nil {
				return err
			}
		}
		if p.Podcast.Type != "" && p.Podcast.Type != "full" && p.Podcast.Type != "trailer" && p.Podcast.Type != "bonus" {
			return errors.New("episode type must be full, trailer, or bonus")
		}
		if p.Podcast.Episode < 0 || p.Podcast.Season < 0 {
			return errors.New("episode and season numbers cannot be negative")
		}
		if len(strings.TrimSpace(p.PodcastGUID)) > 500 || strings.ContainsAny(p.PodcastGUID, "\r\n") {
			return errors.New("podcast GUID is invalid")
		}
	} else if strings.TrimSpace(p.PodcastGUID) != "" || p.Podcast != (PodcastEpisode{}) {
		return errors.New("only podcast episodes can have podcast metadata or a GUID")
	}
	if p.Kind == KindVideo {
		if p.Media == nil {
			if watchURL, _ := firstYouTubeEmbed(p.Markdown); watchURL == "" {
				return errors.New("video publications require an uploaded video or a YouTube embed")
			}
		} else if safeMediaURL(p.Media.URL) == "" || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(p.Media.MIMEType)), "video/") || p.Media.Bytes <= 0 {
			return errors.New("uploaded videos require a safe media URL, video MIME type, and byte length")
		}
	}
	seenDestinations := make(map[Destination]bool, len(p.Destinations))
	for _, destination := range p.Destinations {
		if !destination.Valid() || seenDestinations[destination] {
			return fmt.Errorf("unsupported or duplicate destination %q", destination)
		}
		if destination == DestinationPodcast && p.Kind != KindPodcast {
			return errors.New("podcast RSS can only be selected for podcast episodes")
		}
		if destination == DestinationYouTube && (p.Kind != KindVideo || p.Media == nil || p.Access != AccessPublic) {
			return errors.New("YouTube publishing requires a public Video post with an uploaded video file")
		}
		seenDestinations[destination] = true
	}
	if seenDestinations[DestinationEmail] && len(p.EmailStreams) == 0 {
		return errors.New("email delivery requires at least one selected stream")
	}
	seenStreams := make(map[string]bool, len(p.EmailStreams))
	for _, stream := range p.EmailStreams {
		if !validNewsletterStream(stream) || seenStreams[stream] {
			return fmt.Errorf("unsupported or duplicate email stream %q", stream)
		}
		seenStreams[stream] = true
	}
	return nil
}

func (p *Publication) RequiresPermanentPaywallAcknowledgement() bool {
	if p == nil || p.Access != AccessMembers || p.PublicAt != nil {
		return false
	}
	for _, tag := range p.Tags {
		switch strings.ToLower(strings.TrimSpace(tag)) {
		case "breaking", "security", "security-advisory", "vulnerability", "cve":
			return true
		}
	}
	return false
}

func (p *Publication) ValidatePublicationPolicy() error {
	if p.RequiresPermanentPaywallAcknowledgement() && !p.PermanentPaywallAcknowledged {
		return errors.New("confirm the permanent member paywall for breaking or security reporting, or set a public release time")
	}
	return nil
}

func (series PublicationSeries) Valid() bool {
	switch series {
	case SeriesArticles, SeriesLastWeekInBitcoin, SeriesBitcoinCore, SeriesDeepDives, SeriesInterviews, SeriesPodcasts, SeriesFridayShow:
		return true
	default:
		return false
	}
}

func (series PublicationSeries) Label() string {
	switch series {
	case SeriesArticles:
		return "Articles"
	case SeriesLastWeekInBitcoin:
		return "Last Week in Bitcoin"
	case SeriesBitcoinCore:
		return "This Week in Bitcoin Core"
	case SeriesDeepDives:
		return "Deep dives"
	case SeriesInterviews:
		return "Interviews"
	case SeriesPodcasts:
		return "Podcasts"
	case SeriesFridayShow:
		return "Friday show"
	default:
		return "Insider"
	}
}

func (series PublicationSeries) NewsletterStream() string {
	switch series {
	case SeriesArticles:
		// Standalone articles have no implied newsletter audience.
		return ""
	case SeriesLastWeekInBitcoin, SeriesBitcoinCore, SeriesDeepDives, SeriesInterviews, SeriesPodcasts, SeriesFridayShow:
		return "insider." + string(series)
	default:
		return "insider.deep-dives"
	}
}

func (p *Publication) EffectiveAccess(now time.Time) AccessLevel {
	if p == nil {
		return AccessMembers
	}
	if p.Access != AccessPublic && p.PublicAt != nil && !p.PublicAt.After(now) {
		return AccessPublic
	}
	return p.Access
}

func (p *Publication) AccessLabel(now time.Time) string {
	switch p.EffectiveAccess(now) {
	case AccessPublic:
		count, credit := p.publicAccessFunding(now)
		if count == 1 && credit != nil {
			return "Open access · Funded by " + strings.TrimSpace(credit.Name)
		}
		if count == 1 {
			return "Open access · Funded by a reader"
		}
		if count > 1 {
			return "Open access · Funded by " + strconv.Itoa(count) + " readers"
		}
		return "Open access"
	case AccessSubscribers:
		return "Free subscribers"
	default:
		return "Insider members"
	}
}

func (p *Publication) AccessExplanation(now time.Time) string {
	count, credit := p.publicAccessFunding(now)
	if count == 1 && credit != nil {
		return strings.TrimSpace(credit.Name) + " funded public access to this article."
	}
	if count == 1 {
		return "A reader funded public access to this article."
	}
	if count > 1 {
		return strconv.Itoa(count) + " readers funded public access to this article."
	}
	if strings.TrimSpace(p.AccessReason) != "" {
		return strings.TrimSpace(p.AccessReason)
	}
	if p.EffectiveAccess(now) == AccessPublic {
		if p.Access != AccessPublic && p.PublicAt != nil {
			return "Member support funded this reporting before it entered the open archive."
		}
		return "Open so this reporting can travel across the web, RSS, and Nostr."
	}
	if p.PublicAt != nil {
		return "Early access now; this publication enters the open archive on " + p.PublicAt.Format("Jan 2, 2006") + "."
	}
	if p.Access == AccessSubscribers {
		return "Free for email readers who choose to receive bitcoin++ Insider."
	}
	return "Member-funded reporting supports the original research and editorial work behind this publication."
}

func (p *Publication) publicAccessFunding(now time.Time) (int, *PublicAccessCredit) {
	if p == nil || p.EffectiveAccess(now) != AccessPublic {
		return 0, nil
	}
	count := p.PublicAccessContributorCount
	if count == 0 && len(p.PublicAccessCredits) > 0 {
		count = len(p.PublicAccessCredits)
	}
	if count > 0 {
		if count == 1 && len(p.PublicAccessCredits) == 1 {
			return count, &p.PublicAccessCredits[0]
		}
		return count, nil
	}
	if p.PublicAccessCredit != nil && strings.TrimSpace(p.PublicAccessCredit.Name) != "" {
		return 1, p.PublicAccessCredit
	}
	return 0, nil
}

type MemberStatus string

const (
	MemberNone     MemberStatus = "none"
	MemberTrialing MemberStatus = "trialing"
	MemberActive   MemberStatus = "active"
	MemberPastDue  MemberStatus = "past_due"
	MemberCanceled MemberStatus = "canceled"
)

func (destination Destination) Valid() bool {
	switch destination {
	case DestinationWeb, DestinationEmail, DestinationNostr, DestinationX, DestinationPodcast, DestinationYouTube:
		return true
	default:
		return false
	}
}

func (p *Publication) DeliversTo(destination Destination) bool {
	if destination == DestinationWeb {
		return true
	}
	for _, selected := range p.Destinations {
		if selected == destination {
			return true
		}
	}
	return false
}

func validNewsletterStream(stream string) bool {
	for _, series := range []PublicationSeries{SeriesLastWeekInBitcoin, SeriesBitcoinCore, SeriesDeepDives, SeriesInterviews, SeriesPodcasts, SeriesFridayShow} {
		if stream == series.NewsletterStream() {
			return true
		}
	}
	return false
}

type User struct {
	Author
	Email                  string
	Roles                  []string
	Membership             MemberStatus
	SubscriberID           string
	Subscriber             bool
	EntitledPublicationIDs []string
	AccessToken            string
	RefreshToken           string
}

func (u *User) CanWrite() bool {
	return u != nil && (u.CanReport() || u.CanContribute())
}

func (u *User) CanEdit() bool {
	return u != nil && (u.hasRole("insider-editor") || u.hasRole("global-admin"))
}

func (u *User) IsAdmin() bool {
	return u != nil && u.hasRole("global-admin")
}

func (u *User) hasRole(role string) bool {
	for _, current := range u.Roles {
		if current == role {
			return true
		}
	}
	return false
}

func (u *User) IsMember() bool {
	return u != nil && (u.Membership == MemberActive || u.Membership == MemberTrialing)
}

func (u *User) CanReadPublication(publicationID string) bool {
	if u == nil {
		return false
	}
	if u.IsMember() {
		return true
	}
	for _, entitledID := range u.EntitledPublicationIDs {
		if entitledID == publicationID {
			return true
		}
	}
	return false
}

func (u *User) CanRead(publication *Publication, now time.Time) bool {
	if publication == nil {
		return false
	}
	switch publication.EffectiveAccess(now) {
	case AccessPublic:
		return true
	case AccessSubscribers:
		return u != nil && (u.Subscriber || u.IsMember())
	default:
		return u.CanReadPublication(publication.ID)
	}
}

type Destination string

const (
	DestinationWeb     Destination = "web"
	DestinationEmail   Destination = "email"
	DestinationNostr   Destination = "nostr"
	DestinationX       Destination = "x"
	DestinationPodcast Destination = "podcast_rss"
	DestinationYouTube Destination = "youtube"
)

type DeliveryStatus string

const (
	DeliveryPending       DeliveryStatus = "pending"
	DeliveryProcessing    DeliveryStatus = "processing"
	DeliveryAccepted      DeliveryStatus = "accepted"
	DeliveryPublished     DeliveryStatus = "published"
	DeliveryWaitingConfig DeliveryStatus = "waiting_configuration"
	DeliveryFailed        DeliveryStatus = "failed"
	DeliveryCanceled      DeliveryStatus = "canceled"
	DeliveryNeedsReview   DeliveryStatus = "needs_review"
)

type Delivery struct {
	ID             string
	PublicationID  string
	Destination    Destination
	Status         DeliveryStatus
	ExternalID     string
	Attempts       int
	LastError      string
	IdempotencyKey string
	AvailableAt    time.Time
	LeaseUntil     *time.Time
	LeasedBy       string
	MaxAttempts    int
	CompletedAt    *time.Time
	Payload        json.RawMessage
	RelayReceipts  []NostrRelayReceipt `json:"-"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type NostrSigningState string

const (
	NostrSigningRequesting       NostrSigningState = "requesting"
	NostrSigningAwaitingApproval NostrSigningState = "awaiting_approval"
	NostrSigningSigned           NostrSigningState = "signed"
	NostrSigningFailed           NostrSigningState = "failed"
)

type SignedNostrEvent struct {
	ID        string     `json:"id"`
	PubKey    string     `json:"pubkey"`
	CreatedAt int64      `json:"created_at"`
	Kind      int        `json:"kind"`
	Tags      [][]string `json:"tags"`
	Content   string     `json:"content"`
	Sig       string     `json:"sig"`
}

type NostrSigning struct {
	PublicationID    string
	RequestID        string
	State            NostrSigningState
	SourceDigest     string
	UnsignedEvent    NostrEvent
	SignedEvent      *SignedNostrEvent
	AuthorizationURL string
	EventID          string
	SignerPubKey     string
	RequestedBy      string
	LastError        string
	RequestedAt      time.Time
	SignedAt         *time.Time
	UpdatedAt        time.Time
}

type OpenEvent struct {
	RecipientHash string
	TokenHash     string
	PublicationID string
	OpenedAt      time.Time
	UserAgentHash string
}

type PublicationStats struct {
	Recipients        int
	Scheduled         int
	Sent              int
	Delivered         int
	Bounced           int
	Complained        int
	UniqueOpens       int
	TotalOpens        int
	WebViews          int
	CampaignStatus    string
	CampaignLastError string
}
