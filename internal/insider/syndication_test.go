package insider

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testPublication() *Publication {
	now := time.Date(2026, time.September, 12, 12, 30, 0, 0, time.UTC)
	return &Publication{ID: "10000000-0000-4000-8000-000000000001", Slug: "relay-policy", Kind: KindPodcast, Status: StatusPublished, Access: AccessPublic, Series: SeriesPodcasts, Title: "Relay policy", Dek: "A useful summary", Markdown: "## Body\n\nUseful **signal**.", HTML: string(RenderMarkdown("## Body\n\nUseful **signal**.")), CoverURL: "https://cdn.example/cover.jpg", Tags: []string{"bitcoin", "policy"}, Authors: []Author{{PersonID: "author", Name: "Nifty"}}, Media: &Media{URL: "https://cdn.example/episode.mp3", MIMEType: "audio/mpeg", Bytes: 2048, Duration: time.Hour + 2*time.Minute + 3*time.Second}, CreatedAt: now, UpdatedAt: now, PublishedAt: &now}
}

func TestOpenTrackingTokenIsOpaqueAndAuthenticated(t *testing.T) {
	secret := []byte("test secret")
	token := OpenTrackingToken(secret, "10000000-0000-4000-8000-000000000001", "reader@example.com")
	if strings.Contains(token, "reader@example.com") {
		t.Fatal("tracking token leaked recipient")
	}
	publication, recipientHash, ok := ParseOpenTrackingToken(secret, token)
	if !ok || publication != "10000000-0000-4000-8000-000000000001" || recipientHash == "" {
		t.Fatalf("token did not round trip: %q %q %v", publication, recipientHash, ok)
	}
	tampered := token[:len(token)-1] + "A"
	if _, _, ok := ParseOpenTrackingToken(secret, tampered); ok {
		t.Fatal("tampered token validated")
	}
}

func TestLongFormNostrEventUsesNIP23(t *testing.T) {
	event := longFormNostrEvent(testPublication(), "https://insider.btcpp.dev/p/relay-policy")
	if event.Kind != 30023 || event.Content != testPublication().Markdown {
		t.Fatalf("unexpected event: %#v", event)
	}
	wants := map[string]bool{"d": false, "title": false, "summary": false, "published_at": false, "image": false, "t": false, "r": false}
	for _, tag := range event.Tags {
		wants[tag[0]] = true
	}
	for tag, found := range wants {
		if !found {
			t.Errorf("missing %s tag", tag)
		}
	}
}

func TestMemberArticleNostrEventContainsPreviewNotFullBody(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("opening signal ", 20) + "private-finish-marker"
	event := longFormNostrEvent(publication, "https://insider.btcpp.dev/p/relay-policy")
	if strings.Contains(event.Content, "private-finish-marker") || !strings.Contains(event.Content, "Read the full article") {
		t.Fatalf("member Nostr content was not redacted: %q", event.Content)
	}
	foundAccess := false
	for _, tag := range event.Tags {
		if len(tag) == 2 && tag[0] == "access" && tag[1] == "members" {
			foundAccess = true
		}
	}
	if !foundAccess {
		t.Fatalf("member Nostr event lacks access tag: %#v", event.Tags)
	}
}

func TestMemberPublicationXWebhookIsPublicPreviewOnly(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.Markdown = strings.Repeat("opening signal ", 20) + "private-finish-marker"
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	var payload []byte
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"external_id":"12345"}`)
	}))
	defer receiver.Close()
	publisher := Publisher{BaseURL: "https://insider.btcpp.dev", WebhookURL: receiver.URL, HTTPClient: receiver.Client()}
	delivery := &Delivery{PublicationID: publication.ID, Destination: DestinationX, IdempotencyKey: "publication:" + publication.ID + ":x"}
	if _, err := publisher.Deliver(context.Background(), publication, delivery); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(payload) || strings.Contains(string(payload), "private-finish-marker") {
		t.Fatalf("member webhook leaked full content: %s", payload)
	}
}

func TestSyndicationContinuationAtPaywallCutoff(t *testing.T) {
	const canonical = "https://insider.btcpp.dev/p/relay-policy"
	const continuation = "[Read the full article on bitcoin++ Insider Edition](<" + canonical + ">)"
	for _, access := range []AccessLevel{AccessMembers, AccessSubscribers, AccessPublic} {
		for _, cutoff := range []struct {
			name, source, preview string
		}{
			{"default", strings.Repeat("opening ", 20) + "private-finish-marker", "opening opening opening opening…"},
			{"editor", "Opening paragraph.\n\n" + EditorPreviewBreak + "\n\nprivate-finish-marker", "Opening paragraph.…"},
		} {
			t.Run(string(access)+"/"+cutoff.name, func(t *testing.T) {
				publication := testPublication()
				publication.Access, publication.Markdown = access, cutoff.source
				publication.HTML = string(RenderMarkdown(publication.Markdown))
				var payload struct {
					Publication  *Publication `json:"publication"`
					CanonicalURL string       `json:"canonical_url"`
				}
				receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					_, _ = io.WriteString(w, `{"external_id":"12345"}`)
				}))
				defer receiver.Close()
				publisher := Publisher{BaseURL: "https://insider.btcpp.dev", WebhookURL: receiver.URL, HTTPClient: receiver.Client()}
				delivery := &Delivery{PublicationID: publication.ID, Destination: DestinationX, IdempotencyKey: "test-continuation"}
				if _, err := publisher.Deliver(context.Background(), publication, delivery); err != nil {
					t.Fatal(err)
				}
				if payload.Publication == nil || payload.CanonicalURL != canonical {
					t.Fatalf("missing article or canonical URL: %#v", payload)
				}
				event := longFormNostrEvent(publication, canonical)
				want := cutoff.preview + "\n\n" + continuation
				if access == AccessPublic {
					want = WithoutEditorPreviewBreak(cutoff.source)
					if payload.Publication.HTML != publication.HTML || payload.Publication.Media == nil {
						t.Fatal("public article HTML or media was changed")
					}
				} else {
					if payload.Publication.Media != nil || strings.Contains(payload.Publication.HTML, "private-finish-marker") {
						t.Fatal("protected body or media leaked into the webhook")
					}
					for _, rendered := range []string{payload.Publication.HTML, string(RenderMarkdown(event.Content))} {
						linkAt := strings.Index(rendered, `href="`+canonical+`"`)
						cutoffAt := strings.Index(rendered, "…")
						if cutoffAt < 0 || linkAt < cutoffAt || strings.Count(rendered, `href="`+canonical+`"`) != 1 {
							t.Fatalf("expected one clickable continuation after the cutoff: %s", rendered)
						}
					}
				}
				for channel, body := range map[string]string{"nostr": event.Content, "x": payload.Publication.Markdown} {
					if body != want {
						t.Errorf("%s article = %q, want %q", channel, body, want)
					}
				}
				if publication.Markdown != cutoff.source || publication.Media == nil {
					t.Fatal("syndication modified the original article")
				}
			})
		}
	}
}

func TestEmailCampaignUsesStreamsAndNeverLeaksMemberBody(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.EmailStreams = []string{"insider.deep-dives", "insider.interviews"}
	publication.EmailSubject = "Subject override"
	publication.EmailPreview = "Inbox preview"
	publication.Markdown = strings.Repeat("opening signal ", 20) + "private-finish-marker"
	var request directMailerJob

	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertDirectMailerAuth(t, r, "mail-secret")
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer receiver.Close()
	delivery := &Delivery{
		ID: "20000000-0000-4000-8000-000000000001", PublicationID: publication.ID, Destination: DestinationEmail,
		IdempotencyKey: "publication:" + publication.ID + ":email", AvailableAt: time.Now().UTC(),
	}
	publisher := Publisher{BaseURL: "https://insider.btcpp.dev", Mailer: testCampaignMailer(receiver.URL), HTTPClient: receiver.Client()}
	audience := &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: append([]string(nil), publication.EmailStreams...), DeliveryMode: DeliveryAsPublished, Recipients: []CampaignRecipient{{SubscriberID: "30000000-0000-4000-8000-000000000001", Email: "reader@example.com"}}, FrozenAt: time.Now().UTC()}
	result, err := publisher.DeliverCampaign(context.Background(), publication, delivery, audience, []byte("link-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if result.ExternalID != "insider-campaign:"+delivery.ID || result.RecipientCount != 1 {
		t.Fatalf("unexpected campaign result: %#v", result)
	}
	if strings.Contains(request.Text, "private-finish-marker") || !strings.Contains(request.Text, "Continue reading as an Insider member") {
		t.Fatalf("member campaign leaked its full body: %q", request.Text)
	}
	if request.Subject != publication.EmailSubject || !strings.Contains(request.HTML, publication.EmailPreview) {
		t.Fatalf("metadata changed: %#v", request)
	}
	if !strings.Contains(request.Text, "/preferences/") || !strings.Contains(request.HTML, "/o/") || !strings.Contains(request.HTML, "Continue reading as an Insider member") {
		t.Fatalf("recipient links missing: %#v", request)
	}

}

func TestSubscriberEmailCampaignMayContainSubscriberBody(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessSubscribers
	publication.EmailStreams = []string{SeriesPodcasts.NewsletterStream()}
	publication.Markdown += "\n\n" + EditorPreviewBreak + "\n\nsubscriber-finish-marker"
	var request directMailerJob
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer receiver.Close()
	publisher := Publisher{BaseURL: "https://insider.btcpp.dev", Mailer: testCampaignMailer(receiver.URL), HTTPClient: receiver.Client()}
	delivery := &Delivery{ID: "20000000-0000-4000-8000-000000000002", PublicationID: publication.ID, Destination: DestinationEmail, IdempotencyKey: "email-key", AvailableAt: time.Now().UTC()}
	audience := &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: append([]string(nil), publication.EmailStreams...), DeliveryMode: DeliveryAsPublished, Recipients: []CampaignRecipient{{SubscriberID: "30000000-0000-4000-8000-000000000002", Email: "reader@example.com"}}, FrozenAt: time.Now().UTC()}
	if _, err := publisher.DeliverCampaign(context.Background(), publication, delivery, audience, []byte("link-secret")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(request.Text, "subscriber-finish-marker") {
		t.Fatal("subscriber email unexpectedly received only a public preview")
	}
	if strings.Contains(request.Text, EditorPreviewBreak) {
		t.Fatal("editor-only preview marker leaked into subscriber email")
	}
}

func TestPodcastFeedHasStableGUIDAndEnclosure(t *testing.T) {
	publication := testPublication()
	publication.PodcastGUID = "substack:legacy-episode-42"
	feed, err := PodcastFeed([]*Publication{publication}, "https://insider.btcpp.dev", "https://insider.btcpp.dev/art.jpg")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Channel struct {
			Items []struct {
				GUID      string `xml:"guid"`
				Duration  string `xml:"duration"`
				Enclosure struct {
					URL    string `xml:"url,attr"`
					Length int64  `xml:"length,attr"`
					Type   string `xml:"type,attr"`
				} `xml:"enclosure"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(feed, &document); err != nil {
		t.Fatalf("invalid XML: %v\n%s", err, feed)
	}
	if len(document.Channel.Items) != 1 {
		t.Fatalf("got %d items", len(document.Channel.Items))
	}
	item := document.Channel.Items[0]
	if item.GUID != publication.PodcastGUID || item.Enclosure.URL == "" || item.Enclosure.Length != 2048 || item.Enclosure.Type != "audio/mpeg" {
		t.Fatalf("incomplete podcast item: %#v", item)
	}
	if !strings.Contains(string(feed), `<itunes:duration>01:02:03</itunes:duration>`) {
		t.Fatalf("missing duration: %s", feed)
	}
}

func TestPodcastFeedDoesNotExposeMemberEnclosure(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	feed, err := PodcastFeed([]*Publication{publication}, "https://insider.btcpp.dev", "https://insider.btcpp.dev/art.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(feed), publication.Media.URL) || strings.Contains(string(feed), "<item>") {
		t.Fatalf("public podcast feed exposed member media: %s", feed)
	}
}

func TestArticleFeedIncludesPublicBodyAndProtectedPreview(t *testing.T) {
	public := testPublication()
	public.Kind = KindArticle
	public.Markdown = "Public **body**."
	member := testPublication()
	member.ID = "20000000-0000-4000-8000-000000000002"
	member.Slug = "member-report"
	member.Kind = KindArticle
	member.Access = AccessMembers
	member.Markdown = strings.Repeat("opening signal ", 20) + "private-finish-marker"
	member.Media = &Media{URL: "https://cdn.example/private.mp3", MIMEType: "audio/mpeg", Bytes: 99}
	feed, modified, err := ArticleFeed([]*Publication{public, member}, "https://insider.btcpp.dev/")
	if err != nil {
		t.Fatal(err)
	}
	markup := string(feed)
	if !strings.Contains(markup, "Public") || !strings.Contains(markup, "body") {
		t.Fatalf("public body is missing: %s", markup)
	}
	if strings.Contains(markup, "private-finish-marker") || strings.Contains(markup, member.Media.URL) {
		t.Fatalf("protected content leaked into feed: %s", markup)
	}
	for _, expected := range []string{"https://insider.btcpp.dev/p/member-report", "Continue reading on bitcoin++ Insider", "<![CDATA[Nifty]]>", `<atom:link href="https://insider.btcpp.dev/feed" rel="self" type="application/rss+xml"></atom:link>`, `<itunes:block><![CDATA[Yes]]></itunes:block>`} {
		if !strings.Contains(markup, expected) {
			t.Errorf("feed is missing %q: %s", expected, markup)
		}
	}
	if modified.IsZero() || !strings.Contains(markup, "<lastBuildDate>") {
		t.Fatalf("feed lacks modification metadata: %s", markup)
	}
	var document struct {
		Channel struct {
			Items []struct {
				GUID string `xml:"guid"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(feed, &document); err != nil || len(document.Channel.Items) != 2 {
		t.Fatalf("invalid article feed: %v %#v", err, document)
	}
}

func TestArticleFeedMatchesSubstackReaderContract(t *testing.T) {
	base := testPublication()
	base.Kind = KindPodcast
	publications := make([]*Publication, 0, 21)
	for index := 0; index < 21; index++ {
		publication := clonePublication(base)
		publication.ID = fmt.Sprintf("publication-%02d", index)
		publication.Slug = fmt.Sprintf("dispatch-%02d", index)
		publication.Title = fmt.Sprintf("Dispatch %02d", index)
		published := base.PublishedAt.Add(-time.Duration(index) * time.Hour)
		publication.PublishedAt = &published
		publications = append(publications, publication)
	}
	feed, _, err := ArticleFeed(publications, "https://insider.btcpp.dev")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Channel struct {
			Title       string `xml:"title"`
			Description string `xml:"description"`
			Self        struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
			Items []struct {
				Title       string `xml:"title"`
				Description string `xml:"description"`
				Link        string `xml:"link"`
				GUID        string `xml:"guid"`
				Creator     string `xml:"creator"`
				Enclosure   struct {
					URL    string `xml:"url,attr"`
					Length int64  `xml:"length,attr"`
					Type   string `xml:"type,attr"`
				} `xml:"enclosure"`
				Content string `xml:"encoded"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(feed, &document); err != nil {
		t.Fatalf("invalid compatibility feed: %v\n%s", err, feed)
	}
	if document.Channel.Title != "bitcoin++'s Insider Edition" || len(document.Channel.Items) != 20 {
		t.Fatalf("channel contract = %q, %d items", document.Channel.Title, len(document.Channel.Items))
	}
	item := document.Channel.Items[0]
	wantURL := "https://insider.btcpp.dev/p/dispatch-00"
	if item.Link != wantURL || item.GUID != wantURL || item.Enclosure.URL != base.Media.URL || item.Enclosure.Type != "audio/mpeg" || item.Enclosure.Length != 0 || item.Content == "" {
		t.Fatalf("first compatibility item = %#v", item)
	}
	if strings.Contains(string(feed), "/p/dispatch-20") || !strings.Contains(string(feed), `xmlns:googleplay="http://www.google.com/schemas/play-podcasts/1.0"`) {
		t.Fatalf("feed window or namespaces do not match the Substack contract: %s", feed)
	}
}

func TestEmailRendersMarkdownAsMarkup(t *testing.T) {
	markup, err := RenderEmail(testPublication(), nil, "https://insider.btcpp.dev", "token", "https://btcpp.dev/settings")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(markup, "<strong>signal</strong>") || strings.Contains(markup, "&lt;strong&gt;signal") {
		t.Fatalf("body HTML was escaped: %s", markup)
	}
	if !strings.Contains(markup, "/o/token.gif") {
		t.Fatal("email is missing the open pixel")
	}
}

func TestCampaignRetryUsesFrozenBodyAndRecipientLinks(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessSubscribers
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, IdempotencyKey: randomUUID(), AvailableAt: time.Now().UTC()}
	audience := &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesPodcasts.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, Recipients: []CampaignRecipient{{SubscriberID: randomUUID(), Email: "reader@example.com"}}, FrozenAt: time.Now().UTC()}
	var received directMailerJob
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer endpoint.Close()
	publisher := Publisher{BaseURL: "https://insider.example.com", Mailer: testCampaignMailer(endpoint.URL)}
	original := publisher.campaignPayload(publication, delivery, audience, []byte("original-secret"))
	var err error
	delivery.Payload, err = json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	publication.Title = "Edited title"
	publication.EmailSubject = "Edited subject"
	publication.Markdown = "Edited body"
	publisher.BaseURL = "https://changed.example.com"
	if _, err = publisher.DeliverCampaign(context.Background(), publication, delivery, audience, []byte("rotated-secret")); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(received)
	want, _ := json.Marshal(original.Jobs[0])
	if string(got) != string(want) {
		t.Fatalf("retry changed frozen request: got %s want %s", got, want)
	}
}

func testCampaignMailer(endpoint string) *DirectMailer {
	return &DirectMailer{Endpoint: endpoint, Secret: "mail-secret", From: "Insider <insider@example.com>", Domain: "example.com"}
}

func TestCampaignPartialQueueFailureRetriesIdenticalMessages(t *testing.T) {
	jobs := map[string]string{}
	attempts := 0
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertDirectMailerAuth(t, r, "mail-secret")
		var job directMailerJob
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			t.Error(err)
		}
		raw, _ := json.Marshal(job)
		if old, ok := jobs[job.JobKey]; ok && old != string(raw) {
			t.Error("changed retry payload")
		}
		jobs[job.JobKey] = string(raw)
		attempts++
		if attempts == 2 {
			http.Error(w, "ambiguous acceptance", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer queue.Close()
	publication := testPublication()
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, IdempotencyKey: randomUUID(), AvailableAt: time.Now().UTC()}
	audience := &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: time.Now().UTC(), Recipients: []CampaignRecipient{{SubscriberID: randomUUID(), Email: "a@example.com"}, {SubscriberID: randomUUID(), Email: "b@example.com"}}}
	publisher := Publisher{BaseURL: "https://insider.example.com", Mailer: testCampaignMailer(queue.URL)}
	payload := publisher.campaignPayload(publication, delivery, audience, []byte("secret"))
	delivery.Payload, _ = json.Marshal(payload)
	if _, err := publisher.DeliverCampaign(context.Background(), publication, delivery, audience, []byte("secret")); err == nil {
		t.Fatal("partial acceptance was marked complete")
	}
	publication.Markdown = "edited"
	result, err := publisher.DeliverCampaign(context.Background(), publication, delivery, audience, []byte("secret"))
	if err != nil || result.RecipientCount != 2 || len(jobs) != 2 || attempts != 4 {
		t.Fatalf("result %#v jobs %d attempts %d err %v", result, len(jobs), attempts, err)
	}
}

func TestCampaignChecksLocalSuppressionBeforeQueueIO(t *testing.T) {
	contacted := false
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contacted = true
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer queue.Close()
	publication := testPublication()
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, IdempotencyKey: randomUUID(), AvailableAt: time.Now().UTC()}
	audience := &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: time.Now().UTC(), Recipients: []CampaignRecipient{{SubscriberID: randomUUID(), Email: "reader@example.com"}}}
	checked := false
	publisher := Publisher{BaseURL: "https://insider.example.com", Mailer: testCampaignMailer(queue.URL), MailerJobAllowed: func(ctx context.Context, key string) (bool, error) { checked = true; return false, nil }}
	result, err := publisher.DeliverCampaign(context.Background(), publication, delivery, audience, []byte("secret"))
	if err != nil || !checked || contacted || result.RecipientCount != 0 {
		t.Fatalf("stopped recipient reached queue: checked=%v contacted=%v result=%#v err=%v", checked, contacted, result, err)
	}
}
