package insider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
)

type NostrEvent struct {
	Kind      int        `json:"kind"`
	CreatedAt int64      `json:"created_at"`
	Content   string     `json:"content"`
	Tags      [][]string `json:"tags"`
}

func LongFormNostrEvent(publication *Publication) NostrEvent {
	return longFormNostrEvent(publication, "")
}

func longFormNostrEvent(publication *Publication, canonicalURL string) NostrEvent {
	publishedAt := publicationTime(publication)
	tags := [][]string{{"d", publication.Slug}, {"title", publication.Title}, {"summary", publication.Dek}, {"published_at", fmt.Sprint(publishedAt.Unix())}, {"series", string(publication.Series)}}
	if canonicalURL != "" {
		tags = append(tags, []string{"r", canonicalURL})
	}
	if publication.CoverURL != "" {
		tags = append(tags, []string{"image", nostrHeaderURL(publication, canonicalURL)})
	}
	for _, tag := range publication.Tags {
		tags = append(tags, []string{"t", tag})
	}
	content := WithoutEditorPreviewBreak(publication.Markdown)
	// Freeze the representation that will be valid when this publication goes
	// live. Using wall-clock time here would make a stored signature become stale
	// merely because a timed public-access boundary passed while it was queued.
	effectiveAccess := publication.EffectiveAccess(publishedAt)
	if effectiveAccess != AccessPublic {
		content = MemberPreviewText(publication.Markdown, MemberPreviewPercent)
		tags = append(tags, []string{"access", string(effectiveAccess)})
		if canonicalURL != "" {
			content += "\n\n" + syndicationReadMoreLink(canonicalURL)
		}
	}
	return NostrEvent{Kind: 30023, CreatedAt: publication.UpdatedAt.Unix(), Content: content, Tags: tags}
}

func syndicationReadMoreLink(canonicalURL string) string {
	return "[Read the full article on bitcoin++ Insider Edition](<" + canonicalURL + ">)"
}

type Publisher struct {
	YouTube            *YouTubePublisher
	X                  *XPublisher
	MergeMailerResults func(context.Context, []directMailerResult) ([]directMailerResult, error)
	MailerJobAllowed   func(context.Context, string) (bool, error)
	DirectoryAllowed   func(context.Context, string, []string) (bool, error)
	BaseURL            string
	WebhookURL         string
	WebhookToken       string
	Mailer             *DirectMailer
	HTTPClient         *http.Client
}

var ErrDestinationNotConfigured = errors.New("destination is not configured")

type DeliveryResult struct {
	ExternalID     string
	RecipientCount int
	Payload        json.RawMessage
}

type campaignRequest struct {
	Jobs             []directMailerJob          `json:"jobs"`
	PublicationID    string                     `json:"publication_id"`
	IdempotencyKey   string                     `json:"idempotency_key"`
	Series           string                     `json:"series"`
	Access           string                     `json:"access"`
	Subject          string                     `json:"subject"`
	PreviewText      string                     `json:"preview_text"`
	BodyMarkdown     string                     `json:"body_markdown"`
	CanonicalURL     string                     `json:"canonical_url"`
	Streams          []string                   `json:"streams"`
	DeliveryMode     string                     `json:"delivery_mode"`
	SendAt           time.Time                  `json:"send_at"`
	AudienceFrozenAt time.Time                  `json:"audience_frozen_at"`
	SuppressedCount  int                        `json:"suppressed_count"`
	Recipients       []campaignRecipientRequest `json:"recipients"`
}

type campaignRecipientRequest struct {
	SubscriberID    string `json:"subscriber_id"`
	Email           string `json:"email"`
	SharedContactID string `json:"shared_contact_id,omitempty"`
	ArticleURL      string `json:"article_url"`
	PreferencesURL  string `json:"preferences_url"`
	OpenTrackingURL string `json:"open_tracking_url"`
	UnsubscribeURL  string `json:"unsubscribe_url"`
}

type CampaignStats struct {
	Status              string `json:"status"`
	RecipientCount      int    `json:"accepted_recipient_count"`
	ScheduledCount      int    `json:"scheduled_count"`
	SentCount           int    `json:"sent_count"`
	DeliveredCount      int    `json:"delivered_count"`
	BouncedCount        int    `json:"bounced_count"`
	ComplainedCount     int    `json:"complained_count"`
	EstimatedUniqueOpen int    `json:"estimated_unique_opens"`
	EstimatedTotalOpen  int    `json:"estimated_total_opens"`
	LastError           string `json:"last_error"`
}

func (publisher *Publisher) ConfiguredDestinations() []Destination {
	var configured []Destination
	if publisher.Mailer != nil && publisher.Mailer.Validate() == nil {
		configured = append(configured, DestinationEmail)
	}
	if (publisher.X == nil && strings.TrimSpace(publisher.WebhookURL) != "") || (publisher.X != nil && publisher.X.TokenSource == nil && publisher.X.Token != "") {
		configured = append(configured, DestinationX)
	}
	return configured
}

func (publisher *Publisher) Deliver(ctx context.Context, publication *Publication, delivery *Delivery) (DeliveryResult, error) {
	if publication == nil || delivery == nil || publication.ID != delivery.PublicationID {
		return DeliveryResult{}, errors.New("publication and delivery do not match")
	}
	switch delivery.Destination {
	case DestinationEmail:
		return DeliveryResult{}, errors.New("email delivery requires a frozen Insider audience")
	case DestinationX:
		if publisher.X != nil && (publisher.X.Token != "" || publisher.X.TokenSource != nil) {
			return publisher.X.Deliver(ctx, publication, delivery, publisher.canonicalURL(publication))
		}
		if publication.XFormat == "article" {
			return DeliveryResult{}, fmt.Errorf("%w: native X Articles require an X user access token", ErrDestinationNotConfigured)
		}
		return publisher.deliverWebhook(ctx, publication, delivery)
	case DestinationYouTube:
		return publisher.YouTube.Deliver(ctx, publication, delivery, publisher.canonicalURL(publication))
	default:
		return DeliveryResult{}, fmt.Errorf("destination %q does not require an external worker", delivery.Destination)
	}
}

func (publisher *Publisher) DeliverCampaign(ctx context.Context, publication *Publication, delivery *Delivery, audience *CampaignAudience, secret []byte) (DeliveryResult, error) {
	if audience == nil || audience.DeliveryID != delivery.ID || audience.PublicationID != publication.ID || audience.IdempotencyKey != delivery.IdempotencyKey {
		return DeliveryResult{}, errors.New("email delivery and frozen audience do not match")
	}
	if err := audience.Validate(); err != nil {
		return DeliveryResult{}, err
	}
	if len(secret) == 0 {
		return DeliveryResult{}, errors.New("subscriber link signing secret is not configured")
	}
	return publisher.deliverCampaign(ctx, publication, delivery, audience, secret)
}

func (publisher *Publisher) deliverCampaign(ctx context.Context, publication *Publication, delivery *Delivery, audience *CampaignAudience, secret []byte) (DeliveryResult, error) {
	if publisher.Mailer == nil || publisher.Mailer.Validate() != nil {
		return DeliveryResult{}, fmt.Errorf("%w: direct mailer", ErrDestinationNotConfigured)
	}
	var payload campaignRequest
	if validEmailPayload(delivery.Payload) {
		if err := json.Unmarshal(delivery.Payload, &payload); err != nil {
			return DeliveryResult{}, err
		}
		if payload.PublicationID != publication.ID || payload.IdempotencyKey != delivery.IdempotencyKey {
			return DeliveryResult{}, errors.New("frozen email payload identity mismatch")
		}
	}
	if !validEmailPayload(delivery.Payload) {
		payload = publisher.campaignPayload(publication, delivery, audience, secret)
	}
	if len(payload.Jobs) != len(payload.Recipients) {
		return DeliveryResult{}, errors.New("campaign has no frozen mailer jobs")
	}
	accepted := 0
	for _, job := range payload.Jobs {
		if publisher.DirectoryAllowed != nil {
			allowed, err := publisher.DirectoryAllowed(ctx, job.To, audience.Streams)
			if err != nil {
				return DeliveryResult{}, err
			}
			if !allowed {
				continue
			}
		}
		if publisher.MailerJobAllowed != nil {
			allowed, err := publisher.MailerJobAllowed(ctx, job.JobKey)
			if err != nil {
				return DeliveryResult{}, err
			}
			if !allowed {
				continue
			}
		}
		if _, err := publisher.Mailer.sendJob(ctx, job); err != nil {
			return DeliveryResult{}, err
		}
		accepted++
	}
	return DeliveryResult{ExternalID: "insider-campaign:" + delivery.ID, RecipientCount: accepted}, nil
}

func (publisher *Publisher) campaignPayload(publication *Publication, delivery *Delivery, audience *CampaignAudience, secret []byte) campaignRequest {
	canonicalURL := publisher.canonicalURL(publication)
	subject := strings.TrimSpace(publication.EmailSubject)
	if subject == "" {
		subject = publication.Title
	}
	preview := strings.TrimSpace(publication.EmailPreview)
	if preview == "" {
		preview = publication.Dek
	}
	bodyMarkdown := WithoutEditorPreviewBreak(publication.Markdown)
	if publication.EffectiveAccess(audience.FrozenAt) == AccessMembers {
		bodyMarkdown = MemberPreviewText(publication.Markdown, MemberPreviewPercent) +
			"\n\n[Continue reading as an Insider member](" + canonicalURL + ")"
	} else if !strings.Contains(bodyMarkdown, canonicalURL) {
		bodyMarkdown += "\n\n[Read on bitcoin++ Insider](" + canonicalURL + ")"
	}
	payload := campaignRequest{
		PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey,
		Series: string(publication.Series), Access: string(publication.Access), Subject: subject,
		PreviewText: preview, BodyMarkdown: bodyMarkdown, CanonicalURL: canonicalURL,
		Streams: append([]string(nil), audience.Streams...), DeliveryMode: string(audience.DeliveryMode),
		SendAt: delivery.AvailableAt.UTC(), AudienceFrozenAt: audience.FrozenAt.UTC(), SuppressedCount: audience.Suppressed,
	}
	articleLinkExpiry := audience.FrozenAt.Add(14 * 24 * time.Hour)
	preferenceLinkExpiry := audience.FrozenAt.Add(180 * 24 * time.Hour)
	for _, recipient := range audience.Recipients {
		articleURL := canonicalURL
		if publication.EffectiveAccess(audience.FrozenAt) == AccessSubscribers {
			token := signedSubscriberLink(secret, subscriberLinkArticle, recipient.SubscriberID, publication.ID, articleLinkExpiry)
			articleURL = strings.TrimRight(publisher.BaseURL, "/") + "/auth/subscriber?token=" + url.QueryEscape(token)
		}
		preferenceToken := signedSubscriberLink(secret, subscriberLinkPreferences, recipient.SubscriberID, "", preferenceLinkExpiry)
		payload.Recipients = append(payload.Recipients, campaignRecipientRequest{
			SubscriberID: recipient.SubscriberID, Email: recipient.Email, SharedContactID: recipient.SharedContactID,
			ArticleURL:      articleURL,
			PreferencesURL:  strings.TrimRight(publisher.BaseURL, "/") + "/preferences/" + url.PathEscape(preferenceToken),
			UnsubscribeURL:  strings.TrimRight(publisher.BaseURL, "/") + "/unsubscribe/" + url.PathEscape(signedSubscriberLink(secret, subscriberLinkUnsubscribe, recipient.SubscriberID, delivery.ID, preferenceLinkExpiry)),
			OpenTrackingURL: strings.TrimRight(publisher.BaseURL, "/") + "/o/" + OpenTrackingToken(secret, publication.ID, recipient.SubscriberID) + ".gif",
		})
	}
	if publisher.Mailer != nil {
		from, _ := mail.ParseAddress(publisher.Mailer.From)
		if from != nil {
			for _, recipient := range payload.Recipients {
				body := strings.ReplaceAll(payload.BodyMarkdown, payload.CanonicalURL, recipient.ArticleURL)
				if publication.Kind == KindDigest {
					for canonical, id := range publication.DigestLinks {
						token := signedSubscriberLink(secret, subscriberLinkArticle, recipient.SubscriberID, id, articleLinkExpiry)
						link := strings.TrimRight(publisher.BaseURL, "/") + "/auth/subscriber?token=" + url.QueryEscape(token)
						body = strings.ReplaceAll(body, "]("+canonical+")", "]("+link+")")
					}
				}
				text := payload.Subject + "\n\n" + body + "\n\nManage your subscription: " + recipient.PreferencesURL
				rendered := "<!doctype html><html><body><div style=\"display:none;max-height:0;overflow:hidden\">" + html.EscapeString(payload.PreviewText) + "</div><h1>" + html.EscapeString(payload.Subject) + "</h1>" + string(RenderMarkdown(body)) + "<p><a href=\"" + html.EscapeString(recipient.ArticleURL) + "\">Read on bitcoin++ Insider</a></p><p>You received this from bitcoin++ Insider. <a href=\"" + html.EscapeString(recipient.PreferencesURL) + "\">Manage subscription</a>.</p><img alt=\"\" width=\"1\" height=\"1\" src=\"" + html.EscapeString(recipient.OpenTrackingURL) + "\"></body></html>"
				payload.Jobs = append(payload.Jobs, directMailerJob{JobKey: campaignJobKey(delivery.ID, recipient.SubscriberID), To: recipient.Email, From: from.Address, FromName: from.Name, Domain: publisher.Mailer.Domain, Subject: payload.Subject, Text: text, HTML: rendered, SendAt: payload.SendAt.Unix(), UnsubscribeURL: recipient.UnsubscribeURL})
			}
		}
	}
	return payload
}

func (publisher *Publisher) deliverWebhook(ctx context.Context, publication *Publication, delivery *Delivery) (DeliveryResult, error) {
	if strings.TrimSpace(publisher.WebhookURL) == "" {
		return DeliveryResult{}, fmt.Errorf("%w: %s webhook", ErrDestinationNotConfigured, delivery.Destination)
	}
	canonicalURL := publisher.canonicalURL(publication)
	outboundPublication := clonePublication(publication)
	outboundPublication.Markdown = WithoutEditorPreviewBreak(publication.Markdown)
	if publication.EffectiveAccess(time.Now().UTC()) != AccessPublic {
		continuation := syndicationReadMoreLink(canonicalURL)
		outboundPublication.Markdown = MemberPreviewText(publication.Markdown, MemberPreviewPercent) + "\n\n" + continuation
		// Keep the redacted HTML renderer: rendering the plain-text preview as
		// Markdown could turn literal code into links or embedded media.
		outboundPublication.HTML = string(RenderMemberPreview(publication.Markdown, MemberPreviewPercent)) + "\n" + string(RenderMarkdown(continuation))
		outboundPublication.Media = nil
	}
	payload := struct {
		Destination    Destination  `json:"destination"`
		IdempotencyKey string       `json:"idempotency_key"`
		Publication    *Publication `json:"publication"`
		CanonicalURL   string       `json:"canonical_url"`
		Nostr          NostrEvent   `json:"nostr,omitempty"`
	}{
		Destination: delivery.Destination, IdempotencyKey: delivery.IdempotencyKey,
		Publication: outboundPublication, CanonicalURL: canonicalURL,
	}
	if delivery.Destination == DestinationNostr {
		payload.Nostr = longFormNostrEvent(publication, canonicalURL)
	}
	var response struct {
		ExternalID string `json:"external_id"`
	}
	if err := publisher.postJSON(ctx, publisher.WebhookURL, publisher.WebhookToken, delivery.IdempotencyKey, payload, &response); err != nil {
		return DeliveryResult{}, err
	}
	if strings.TrimSpace(response.ExternalID) == "" {
		return DeliveryResult{}, errors.New("X adapter did not acknowledge a post ID")
	}
	return DeliveryResult{ExternalID: strings.TrimSpace(response.ExternalID)}, nil
}

func (publisher *Publisher) canonicalURL(publication *Publication) string {
	if publication.Kind == KindDigest {
		return strings.TrimRight(publisher.BaseURL, "/") + "/"
	}
	return strings.TrimRight(publisher.BaseURL, "/") + "/p/" + publication.Slug
}

func (publisher *Publisher) postJSON(ctx context.Context, endpoint, token, idempotencyKey string, payload, output any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	if strings.TrimSpace(token) != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	client := publisher.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
		if detail := strings.TrimSpace(string(message)); detail != "" {
			return fmt.Errorf("destination returned %s: %s", response.Status, detail)
		}
		return fmt.Errorf("destination returned %s", response.Status)
	}
	if output != nil {
		decoder := json.NewDecoder(io.LimitReader(response.Body, 1<<20))
		if err := decoder.Decode(output); err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("decode destination response: %w", err)
		}
	}
	return nil
}

func OpenTrackingToken(secret []byte, publicationID, recipientID string) string {
	recipientHash := sha256.Sum256([]byte(recipientID))
	payload := publicationID + "." + hex.EncodeToString(recipientHash[:12])
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString([]byte(payload + "." + hex.EncodeToString(mac.Sum(nil))))
}

func ParseOpenTrackingToken(secret []byte, token string) (string, string, bool) {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", "", false
	}
	parts := strings.Split(string(decoded), ".")
	if len(parts) != 3 {
		return "", "", false
	}
	payload := parts[0] + "." + parts[1]
	provided, err := hex.DecodeString(parts[2])
	if err != nil {
		return "", "", false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(payload))
	return parts[0], parts[1], hmac.Equal(provided, mac.Sum(nil))
}

func RenderEmail(publication *Publication, recommendations []*Publication, baseURL, openToken, unsubscribeURL string) (string, error) {
	const document = `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>{{.Publication.Title}}</title></head>
<body style="margin:0;background:#f3f0e8;color:#171711;font-family:Arial,sans-serif"><div style="display:none;max-height:0;overflow:hidden">{{.Publication.Dek}}</div>
<table role="presentation" width="100%"><tr><td align="center"><table role="presentation" width="640" style="width:100%;max-width:640px;background:#fff"><tr><td style="padding:24px 36px;border-top:8px solid #f2a900">
<p style="font:800 18px/1 monospace;letter-spacing:.12em">bitcoin++ <span style="color:#b66e00">INSIDER</span></p>
<h1 style="font:800 42px/1.05 Georgia,serif;margin:48px 0 12px">{{.Publication.Title}}</h1><p style="font-size:19px;line-height:1.5;color:#5b594f">{{.Publication.Dek}}</p>
<p style="font-size:13px;text-transform:uppercase;letter-spacing:.08em">By {{range $i, $a := .Publication.Authors}}{{if $i}}, {{end}}{{$a.Name}}{{end}}</p>
<div style="font:17px/1.7 Georgia,serif">{{.Body}}</div>
{{if .Recommendations}}<hr style="border:0;border-top:1px solid #ddd8ca;margin:40px 0"><h2 style="font:700 24px Georgia,serif">Keep reading</h2>{{range .Recommendations}}<p><a style="color:#171711;font-weight:bold" href="{{$.BaseURL}}/p/{{.Slug}}">{{.Title}}</a><br><span style="color:#6d695e">{{.Dek}}</span></p>{{end}}{{end}}
<p style="margin-top:48px"><a href="{{.CanonicalURL}}" style="background:#171711;color:#fff;text-decoration:none;padding:12px 18px;display:inline-block">Read &amp; share on Insider →</a></p>
<p style="font-size:11px;color:#77746a;margin-top:48px">You received this from bitcoin++ Insider. <a href="{{.UnsubscribeURL}}">Manage subscription</a>.</p>
{{if .OpenToken}}<img alt="" width="1" height="1" src="{{.BaseURL}}/o/{{.OpenToken}}.gif" style="display:block;border:0">{{end}}</td></tr></table></td></tr></table></body></html>`
	tmpl, err := template.New("email").Parse(document)
	if err != nil {
		return "", err
	}
	data := struct {
		Publication                                      *Publication
		Recommendations                                  []*Publication
		BaseURL, CanonicalURL, OpenToken, UnsubscribeURL string
		Body                                             template.HTML
	}{
		publication, recommendations, strings.TrimRight(baseURL, "/"), strings.TrimRight(baseURL, "/") + "/p/" + publication.Slug, openToken, unsubscribeURL, RenderMarkdown(publication.Markdown),
	}
	var output bytes.Buffer
	err = tmpl.Execute(&output, data)
	return output.String(), err
}

type podcastRSS struct {
	XMLName xml.Name       `xml:"rss"`
	Version string         `xml:"version,attr"`
	ITunes  string         `xml:"xmlns:itunes,attr"`
	Content string         `xml:"xmlns:content,attr"`
	Atom    string         `xml:"xmlns:atom,attr"`
	Channel podcastChannel `xml:"channel"`
}
type podcastCategory struct {
	Text string `xml:"text,attr"`
}
type podcastSelf struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}
type podcastOwner struct {
	Name  string `xml:"itunes:name"`
	Email string `xml:"itunes:email"`
}
type podcastChannel struct {
	Author      string          `xml:"itunes:author"`
	Owner       podcastOwner    `xml:"itunes:owner"`
	Category    podcastCategory `xml:"itunes:category"`
	Type        string          `xml:"itunes:type"`
	Self        podcastSelf     `xml:"atom:link"`
	Title       string          `xml:"title"`
	Link        string          `xml:"link"`
	Description string          `xml:"description"`
	Language    string          `xml:"language"`
	Explicit    string          `xml:"itunes:explicit"`
	Image       podcastImage    `xml:"itunes:image"`
	Items       []podcastItem   `xml:"item"`
}
type podcastImage struct {
	Href string `xml:"href,attr"`
}
type podcastItem struct {
	EpisodeType string             `xml:"itunes:episodeType"`
	Episode     int                `xml:"itunes:episode,omitempty"`
	Season      int                `xml:"itunes:season,omitempty"`
	Title       string             `xml:"title"`
	GUID        podcastGUIDElement `xml:"guid"`
	Link        string             `xml:"link"`
	Description string             `xml:"description"`
	Content     string             `xml:"content:encoded"`
	PubDate     string             `xml:"pubDate"`
	Duration    string             `xml:"itunes:duration"`
	Explicit    string             `xml:"itunes:explicit"`
	Enclosure   podcastEnclosure   `xml:"enclosure"`
}
type podcastGUIDElement struct {
	IsPermaLink string `xml:"isPermaLink,attr"`
	Value       string `xml:",chardata"`
}
type podcastEnclosure struct {
	URL    string `xml:"url,attr"`
	Length int64  `xml:"length,attr"`
	Type   string `xml:"type,attr"`
}

type articleRSS struct {
	XMLName xml.Name       `xml:"rss"`
	Version string         `xml:"version,attr"`
	Atom    string         `xml:"xmlns:atom,attr"`
	Content string         `xml:"xmlns:content,attr"`
	DC      string         `xml:"xmlns:dc,attr"`
	ITunes  string         `xml:"xmlns:itunes,attr"`
	Google  string         `xml:"xmlns:googleplay,attr"`
	Channel articleChannel `xml:"channel"`
}

type articleChannel struct {
	Title            rssCDATA        `xml:"title"`
	Description      rssCDATA        `xml:"description"`
	Link             string          `xml:"link"`
	Image            rssChannelImage `xml:"image"`
	Generator        string          `xml:"generator"`
	LastBuildDate    string          `xml:"lastBuildDate,omitempty"`
	Self             rssAtomLink     `xml:"atom:link"`
	Copyright        rssCDATA        `xml:"copyright"`
	Language         rssCDATA        `xml:"language"`
	WebMaster        rssCDATA        `xml:"webMaster"`
	ITunesOwner      rssITunesOwner  `xml:"itunes:owner"`
	ITunesAuthor     rssCDATA        `xml:"itunes:author"`
	GooglePlayOwner  rssCDATA        `xml:"googleplay:owner"`
	GooglePlayEmail  rssCDATA        `xml:"googleplay:email"`
	GooglePlayAuthor rssCDATA        `xml:"googleplay:author"`
	ITunesBlock      rssCDATA        `xml:"itunes:block"`
	Items            []articleItem   `xml:"item"`
}

type rssCDATA struct {
	Value string `xml:",cdata"`
}

type rssChannelImage struct {
	URL   string `xml:"url"`
	Title string `xml:"title"`
	Link  string `xml:"link"`
}

type rssITunesOwner struct {
	Email rssCDATA `xml:"itunes:email"`
	Name  rssCDATA `xml:"itunes:name"`
}

type rssAtomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}

type articleItem struct {
	Title       rssCDATA           `xml:"title"`
	Description rssCDATA           `xml:"description"`
	Link        string             `xml:"link"`
	GUID        podcastGUIDElement `xml:"guid"`
	Authors     []rssCDATA         `xml:"dc:creator"`
	PubDate     string             `xml:"pubDate"`
	Enclosure   *podcastEnclosure  `xml:"enclosure,omitempty"`
	Content     rssCDATA           `xml:"content:encoded"`
}

// ArticleFeed renders the public discovery feed. Protected publications are
// intentionally represented by a newly-rendered preview; their complete
// Markdown, HTML, media URL, and podcast enclosure never enter the document.
func ArticleFeed(publications []*Publication, baseURL string) ([]byte, time.Time, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	feed := articleRSS{
		Version: "2.0",
		Atom:    "http://www.w3.org/2005/Atom",
		Content: "http://purl.org/rss/1.0/modules/content/",
		DC:      "http://purl.org/dc/elements/1.1/",
		ITunes:  "http://www.itunes.com/dtds/podcast-1.0.dtd",
		Google:  "http://www.google.com/schemas/play-podcasts/1.0",
		Channel: articleChannel{
			Title:            rssCDATA{Value: "bitcoin++'s Insider Edition"},
			Description:      rssCDATA{Value: `bitcoin++ is an international bitcoin dev conference series. "Insider Edition" is our newsroom covering what's happening in and across the bitcoin++ universe and beyond.`},
			Link:             baseURL,
			Image:            rssChannelImage{URL: baseURL + "/static/podcast-artwork.svg", Title: "bitcoin++'s Insider Edition", Link: baseURL},
			Generator:        "bitcoin++ Insider",
			Self:             rssAtomLink{Href: baseURL + "/feed", Rel: "self", Type: "application/rss+xml"},
			Copyright:        rssCDATA{Value: "btcplusplus LLC"},
			Language:         rssCDATA{Value: "en"},
			WebMaster:        rssCDATA{Value: "hello@btcpp.dev"},
			ITunesOwner:      rssITunesOwner{Email: rssCDATA{Value: "hello@btcpp.dev"}, Name: rssCDATA{Value: "~nifty~"}},
			ITunesAuthor:     rssCDATA{Value: "~nifty~"},
			GooglePlayOwner:  rssCDATA{Value: "hello@btcpp.dev"},
			GooglePlayEmail:  rssCDATA{Value: "hello@btcpp.dev"},
			GooglePlayAuthor: rssCDATA{Value: "~nifty~"},
			ITunesBlock:      rssCDATA{Value: "Yes"},
		},
	}
	var lastModified time.Time
	for _, publication := range publications {
		if publication == nil || publication.Status != StatusPublished || len(feed.Channel.Items) >= 20 {
			continue
		}
		link := baseURL + "/p/" + publication.Slug
		body := string(RenderMarkdown(publication.Markdown))
		if publication.EffectiveAccess(time.Now().UTC()) != AccessPublic {
			body = string(RenderMemberPreview(publication.Markdown, MemberPreviewPercent))
			body += `<p><a href="` + template.HTMLEscapeString(link) + `">Continue reading on bitcoin++ Insider →</a></p>`
		}
		item := articleItem{
			Title: rssCDATA{Value: publication.Title}, Description: rssCDATA{Value: publication.Dek}, Link: link,
			GUID: podcastGUIDElement{IsPermaLink: "false", Value: link}, PubDate: publicationTime(publication).UTC().Format(http.TimeFormat), Content: rssCDATA{Value: body},
		}
		for _, author := range publication.Authors {
			if name := strings.TrimSpace(author.Name); name != "" {
				item.Authors = append(item.Authors, rssCDATA{Value: name})
			}
		}
		if publication.EffectiveAccess(time.Now().UTC()) == AccessPublic && publication.Media != nil && (publication.Kind == KindPodcast || publication.Kind == KindVideo) {
			item.Enclosure = &podcastEnclosure{URL: publication.Media.URL, Type: publication.Media.MIMEType}
		} else if publication.CoverURL != "" {
			item.Enclosure = &podcastEnclosure{URL: publication.CoverURL, Type: coverMIMEType(publication.CoverURL)}
		}
		feed.Channel.Items = append(feed.Channel.Items, item)
		modified := publication.UpdatedAt
		if modified.IsZero() {
			modified = publicationTime(publication)
		}
		if modified.After(lastModified) {
			lastModified = modified
		}
	}
	if !lastModified.IsZero() {
		lastModified = lastModified.UTC().Truncate(time.Second)
		feed.Channel.LastBuildDate = lastModified.Format(http.TimeFormat)
	}
	output, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		return nil, time.Time{}, err
	}
	return append([]byte(xml.Header), output...), lastModified, nil
}

func coverMIMEType(value string) string {
	parsed, err := url.Parse(value)
	if err != nil {
		return "image/jpeg"
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".avif":
		return "image/avif"
	default:
		return "image/jpeg"
	}
}

func PodcastFeed(publications []*Publication, baseURL, artworkURL string, settings ...PodcastShow) ([]byte, error) {
	show := defaultPodcastShow()
	if len(settings) > 0 {
		show = settings[0]
	}
	feed := podcastRSS{Version: "2.0", ITunes: "http://www.itunes.com/dtds/podcast-1.0.dtd", Content: "http://purl.org/rss/1.0/modules/content/", Atom: "http://www.w3.org/2005/Atom", Channel: podcastChannel{Title: show.Title, Link: strings.TrimRight(baseURL, "/") + "/podcasts", Description: show.Description, Language: show.Language, Explicit: fmt.Sprint(show.Explicit), Image: podcastImage{Href: artworkURL}, Author: show.Author, Owner: podcastOwner{Name: show.OwnerName, Email: show.OwnerEmail}, Category: podcastCategory{Text: show.Category}, Type: show.Type, Self: podcastSelf{Href: strings.TrimRight(baseURL, "/") + "/podcast/feed.xml", Rel: "self", Type: "application/rss+xml"}}}
	for _, p := range podcastFeedEpisodes(publications, time.Now().UTC()) {
		guid := podcastGUID(p)
		if p.Podcast.Explicit {
			feed.Channel.Explicit = "true"
		}
		typ := p.Podcast.Type
		if typ == "" {
			typ = "full"
		}
		feed.Channel.Items = append(feed.Channel.Items, podcastItem{Title: p.Title, GUID: podcastGUIDValue(guid), Link: strings.TrimRight(baseURL, "/") + "/p/" + p.Slug, Description: p.Dek, Content: p.HTML, PubDate: publicationTime(p).Format(time.RFC1123Z), Duration: formatDuration(p.Media.Duration), Explicit: fmt.Sprint(p.Podcast.Explicit), EpisodeType: typ, Episode: p.Podcast.Episode, Season: p.Podcast.Season, Enclosure: podcastEnclosure{URL: p.Media.URL, Length: p.Media.Bytes, Type: p.Media.MIMEType}})
	}
	output, err := xml.MarshalIndent(feed, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), output...), nil
}

func podcastFeedEpisodes(publications []*Publication, now time.Time) []*Publication {
	var items []*Publication
	for _, p := range publications {
		if podcastFeedEligible(p, now) {
			items = append(items, p)
		}
	}
	// Keep the original episode when an audio URL or GUID is reused. A later
	// duplicate must not displace an episode already known to podcast clients.
	sort.SliceStable(items, func(i, j int) bool {
		a, b := publicationTime(items[i]), publicationTime(items[j])
		if a.Equal(b) {
			return items[i].ID < items[j].ID
		}
		return a.Before(b)
	})
	seenGUID, seenURL := map[string]bool{}, map[string]bool{}
	var selected []*Publication
	for _, p := range items {
		guid := podcastGUID(p)
		if seenGUID[guid] || seenURL[p.Media.URL] {
			continue
		}
		seenGUID[guid], seenURL[p.Media.URL] = true, true
		selected = append(selected, p)
	}
	// RSS lists newest first; serial ordering is conveyed through iTunes tags.
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	return selected
}

func podcastFeedEligible(p *Publication, now time.Time) bool {
	return p != nil && p.Kind == KindPodcast && p.Status == StatusPublished && !publicationTime(p).After(now) && p.EffectiveAccess(now) == AccessPublic && p.podcastMediaError() == nil
}
func podcastGUIDValue(value string) podcastGUIDElement {
	return podcastGUIDElement{IsPermaLink: "false", Value: value}
}

func formatDuration(duration time.Duration) string {
	total := int(duration.Seconds())
	hours := total / 3600
	minutes := total % 3600 / 60
	seconds := total % 60
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}
