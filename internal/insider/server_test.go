package insider

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBitcoinPlusPlusProfileUsesIdentityButIgnoresInsiderProductClaims(t *testing.T) {
	btcpp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"id":"reader-1","public_id":"reader","profile_url":"/whois/reader","name":"Reader","photo":"/media/reader.jpg","roles":[],"emails":[{"email":"reader@example.com","is_primary":true,"verified_at":"2026-09-01T00:00:00Z"}],"insider_membership":{"status":"active"},"insider_subscriptions":[{"stream":"insider.deep-dives","status":"subscribed"}]}}`)
	}))
	defer btcpp.Close()
	user, err := fetchBitcoinPlusPlusProfile(context.Background(), btcpp.Client(), btcpp.URL, "reader-token")
	if err != nil {
		t.Fatal(err)
	}
	if user.Subscriber || user.IsMember() || user.Email != "reader@example.com" {
		t.Fatalf("OAuth profile imported Insider product state or lost verified email: %#v", user)
	}
	if user.ProfileURL != btcpp.URL+"/whois/reader" || user.PhotoURL != btcpp.URL+"/media/reader.jpg" {
		t.Fatalf("profile links were not resolved: %#v", user.Author)
	}
}

func TestProtocolIDIsStableAndCompact(t *testing.T) {
	const slug = "bitcoin-core-30-policy-surface"
	first := protocolID(slug)
	if first != protocolID(slug) {
		t.Fatal("protocol ID changed for the same publication slug")
	}
	if len(first) != 8 || first != strings.ToUpper(first) {
		t.Fatalf("protocol ID = %q, want eight uppercase hexadecimal characters", first)
	}
	if first == protocolID("another-publication") {
		t.Fatal("different publication slugs received the same protocol ID")
	}
}

func TestEditorialScheduleUsesConfiguredTimezoneAndRejectsDSTGap(t *testing.T) {
	server := NewServer(ServerConfig{
		BaseURL: "http://example.test", EditorialTimezone: "America/Chicago",
	}, NewMemoryStore(), log.New(io.Discard, "", 0))
	got, err := server.parseEditorialTime("2026-09-18T09:30")
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, time.September, 18, 14, 30, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("editorial instant = %s, want %s", got, want)
	}
	if _, err := server.parseEditorialTime("2026-03-08T02:30"); err == nil {
		t.Fatal("nonexistent daylight-saving time was accepted")
	}
}

func TestSchedulingPermanentSecurityPaywallRequiresAcknowledgement(t *testing.T) {
	server := NewServer(ServerConfig{
		BaseURL: "http://example.test", EditorialTimezone: "America/Chicago",
	}, NewMemoryStore(), log.New(io.Discard, "", 0))
	values := url.Values{
		"title": {"Security dispatch"}, "markdown": {"Important public-interest reporting."},
		"kind": {"article"}, "series": {"deep-dives"}, "access": {"members"},
		"tags": {"security"}, "action": {"schedule"},
		"publish_at": {time.Now().In(server.location).Add(48 * time.Hour).Format("2006-01-02T15:04")},
	}
	request := httptest.NewRequest(http.MethodPost, "/studio/articles", strings.NewReader(values.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := server.publicationFromForm(request, nil, &User{Author: Author{PersonID: "editor", Name: "Editor"}, Roles: []string{"insider-editor"}}); err == nil || !strings.Contains(err.Error(), "permanent member paywall") {
		t.Fatalf("unacknowledged schedule validation = %v", err)
	}
	values.Set("permanent_paywall_acknowledged", "yes")
	request = httptest.NewRequest(http.MethodPost, "/studio/articles", strings.NewReader(values.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	publication, err := server.publicationFromForm(request, nil, &User{Author: Author{PersonID: "editor", Name: "Editor"}, Roles: []string{"insider-editor"}})
	if err != nil || !publication.PermanentPaywallAcknowledged {
		t.Fatalf("acknowledged schedule validation = %#v, %v", publication, err)
	}
}

func TestPublicAndStudioFlow(t *testing.T) {
	store := NewMemoryStore(testPublication())
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev", TrackingSecret: []byte("secret"), DemoMode: true, PodcastArtwork: "http://example.test/static/podcast-artwork.svg"}, store, log.New(io.Discard, "", 0))
	testServer := httptest.NewServer(server.Routes())
	defer testServer.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	response, err := client.Get(testServer.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), `class="front-lead"`) || !strings.Contains(string(body), "site-ticker") {
		t.Fatalf("home: %d %s", response.StatusCode, body)
	}
	response, err = client.Get(testServer.URL + "/studio")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.Request.URL.Path != "/studio" {
		t.Fatalf("demo sign-in did not return to studio: %s", response.Request.URL)
	}
	response, err = client.Get(testServer.URL + "/studio/articles/new")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	scheduleResponse, err := client.Get(testServer.URL + "/studio/schedule/resolve?local=2026-03-08T02%3A30")
	if err != nil {
		t.Fatal(err)
	}
	scheduleBody, _ := io.ReadAll(scheduleResponse.Body)
	scheduleResponse.Body.Close()
	if scheduleResponse.StatusCode != http.StatusOK || !strings.Contains(string(scheduleBody), `"valid":false`) || !strings.Contains(string(scheduleBody), "does not exist") {
		t.Fatalf("schedule validation = %d %s", scheduleResponse.StatusCode, scheduleBody)
	}
	csrf := between(string(body), `name="csrf" value="`, `"`)
	if csrf == "" {
		t.Fatal("missing CSRF")
	}
	form := url.Values{"csrf": {csrf}, "title": {"A new dispatch"}, "dek": {"The summary"}, "markdown": {"## Hello\n\nThe story."}, "kind": {"article"}, "access": {"public"}, "action": {"draft"}}
	response, err = client.PostForm(testServer.URL+"/studio/articles", form)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	items, _ := store.List(response.Request.Context(), true)
	if len(items) != 2 {
		t.Fatalf("draft was not saved: %d publications", len(items))
	}
}

func TestHomepageUsesOnlyOpenVideoForAutoplay(t *testing.T) {
	now := time.Now().UTC()
	article := testPublication()
	article.Kind = KindArticle
	article.Media = nil
	article.PublishedAt = pointerTime(now.Add(-time.Hour))
	openVideo := clonePublication(article)
	openVideo.ID, openVideo.Slug, openVideo.Title, openVideo.Kind = "open-video", "open-video", "Open video", KindVideo
	openVideo.Media = &Media{URL: "https://cdn.example/open.mp4", MIMEType: "video/mp4", Bytes: 100}
	openVideo.PublishedAt = pointerTime(now.Add(-2 * time.Hour))
	protectedVideo := clonePublication(openVideo)
	protectedVideo.ID, protectedVideo.Slug, protectedVideo.Title, protectedVideo.Access = "member-video", "member-video", "Member video", AccessMembers
	protectedVideo.Media = &Media{URL: "https://cdn.example/private.mp4", MIMEType: "video/mp4", Bytes: 100}
	protectedVideo.PublishedAt = pointerTime(now.Add(-30 * time.Minute))

	lead, video, _ := homepageSections([]*Publication{protectedVideo, article, openVideo}, now)
	if lead != article {
		t.Fatalf("lead = %#v, want article", lead)
	}
	if video == nil || video.Publication != openVideo || video.DirectURL != openVideo.Media.URL {
		t.Fatalf("homepage video = %#v, want open video", video)
	}

	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev"}, NewMemoryStore(article, openVideo, protectedVideo), log.New(io.Discard, "", 0))
	exchange := httptest.NewRecorder()
	server.Routes().ServeHTTP(exchange, httptest.NewRequest(http.MethodGet, "/", nil))
	body := exchange.Body.String()
	if !strings.Contains(body, `autoplay muted playsinline controls`) || !strings.Contains(body, openVideo.Media.URL) {
		t.Fatalf("homepage omitted open autoplay video: %s", body)
	}
	if strings.Contains(body, protectedVideo.Media.URL) {
		t.Fatal("homepage leaked a protected video URL")
	}
}

func TestFundedOpenAccessBadgeAlwaysIncludesTheFunder(t *testing.T) {
	publication := testPublication()
	publication.PublicAccessCredit = &PublicAccessCredit{
		PersonID: "person-21", PublicID: "ada", Name: "Ada Nakamoto", ProfileURL: "https://btcpp.dev/whois/ada",
	}
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev"}, NewMemoryStore(publication), log.New(io.Discard, "", 0))
	want := "Open access · Funded by Ada Nakamoto"
	tests := []struct {
		path       string
		minimumUse int
	}{
		{"/", 4},
		{"/p/" + publication.Slug, 1}, // The access note retains the credit without repeating it in the masthead.
		{"/search?q=relay", 1},
	}
	for _, test := range tests {
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", test.path, response.Code, response.Body.String())
		}
		if uses := strings.Count(response.Body.String(), want); uses < test.minimumUse {
			t.Errorf("GET %s rendered funded access credit %d times, want at least %d: %s", test.path, uses, test.minimumUse, response.Body.String())
		}
	}
}

func TestArticleContextRailLinksAuthorStoriesAndBitcoinPlusPlusArchive(t *testing.T) {
	publication := testPublication()
	publication.Authors[0].ProfileURL = "https://btcpp.dev/whois/niftynei"
	publication.Authors[0].PhotoURL = "https://btcpp.dev/media/niftynei.jpg"
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev"}, NewMemoryStore(publication), log.New(io.Discard, "", 0))
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug, nil))

	body := response.Body.String()
	for _, expected := range []string{`class="article-context"`, `href="` + authorArchiveURL(publication.Authors[0]) + `"`, `All articles`, `src="https://btcpp.dev/media/niftynei.jpg"`, `href="https://btcpp.dev/events"`, `href="/search?q=bitcoin"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("article context is missing %q: %s", expected, body)
		}
	}
}

func TestHomepageVideoAcceptsYouTubeEmbed(t *testing.T) {
	publication := testPublication()
	publication.Kind = KindVideo
	publication.Media = nil
	publication.Markdown = `[Watch](https://youtu.be/voEbAeS_B5w "youtube-embed")`
	video := homepageVideoFor(publication)
	if video == nil || video.WatchURL != "https://www.youtube.com/watch?v=voEbAeS_B5w" || !strings.Contains(video.EmbedURL, "autoplay=1") || !strings.Contains(video.EmbedURL, "mute=1") {
		t.Fatalf("homepage YouTube video = %#v", video)
	}
}

func TestArticleFeedSupportsConditionalRequests(t *testing.T) {
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev", TrackingSecret: []byte("secret")}, NewMemoryStore(testPublication()), log.New(io.Discard, "", 0))
	request := httptest.NewRequest(http.MethodGet, "/feed", nil)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("feed response = %d %q: %s", response.Code, response.Header().Get("Content-Type"), response.Body.String())
	}
	etag := response.Header().Get("ETag")
	if etag == "" || response.Header().Get("Last-Modified") == "" {
		t.Fatalf("feed cache metadata missing: %#v", response.Header())
	}
	conditional := httptest.NewRequest(http.MethodGet, "/feed.xml", nil)
	conditional.Header.Set("If-None-Match", etag)
	notModified := httptest.NewRecorder()
	server.Routes().ServeHTTP(notModified, conditional)
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("conditional feed response = %d %q", notModified.Code, notModified.Body.String())
	}
}

func TestReaderOAuthCallbackDoesNotRequireEditorialRole(t *testing.T) {
	btcpp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"reader-token"}`)
		case "/api/v1/me":
			if r.Header.Get("Authorization") != "Bearer reader-token" {
				t.Errorf("profile authorization = %q", r.Header.Get("Authorization"))
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":{"id":"reader-1","public_id":"reader","name":"Reader","roles":[],"insider_membership":{"status":"active"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer btcpp.Close()

	server := NewServer(ServerConfig{
		BaseURL:         "http://example.test",
		BitcoinPlusPlus: btcpp.URL,
		OAuth: OAuthConfig{
			BaseURL: btcpp.URL, ClientID: "insider-client", RedirectURL: "http://example.test/auth/callback",
		},
	}, NewMemoryStore(testPublication()), log.New(io.Discard, "", 0))

	loginResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(loginResponse, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	authorizeURL, err := url.Parse(loginResponse.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	loginCookies := loginResponse.Result().Cookies()
	if len(loginCookies) == 0 || authorizeURL.Query().Get("state") == "" {
		t.Fatalf("login did not start OAuth: %s %#v", authorizeURL, loginCookies)
	}

	callbackRequest := httptest.NewRequest(http.MethodGet, "/auth/callback?code=reader-code&state="+url.QueryEscape(authorizeURL.Query().Get("state")), nil)
	callbackRequest.AddCookie(loginCookies[0])
	callbackResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(callbackResponse, callbackRequest)
	if callbackResponse.Code != http.StatusSeeOther || callbackResponse.Header().Get("Location") != "/" {
		t.Fatalf("reader callback = %d %q, body = %s", callbackResponse.Code, callbackResponse.Header().Get("Location"), callbackResponse.Body.String())
	}
	foundSession := false
	for _, cookie := range callbackResponse.Result().Cookies() {
		if cookie.Name == "insider_session" && cookie.Value != "" {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatal("reader OAuth callback did not create a session")
	}
}

func TestEmailSubscriberLinkCreatesArticleScopedSubscriberSession(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessSubscribers
	publication.Markdown = "## Subscriber dispatch\n\n" + strings.Repeat("public-context ", 40) + "subscriber-tail-marker"
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	store := NewMemoryStore(publication)
	subscriber := activateTestSubscriber(t, store)
	secret := []byte("subscriber-link-secret")
	server := NewServer(ServerConfig{
		BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev", TrackingSecret: secret,
	}, store, log.New(io.Discard, "", 0))

	exchange := httptest.NewRecorder()
	token := signedSubscriberLink(secret, subscriberLinkArticle, subscriber.ID, publication.ID, time.Now().UTC().Add(time.Hour))
	server.Routes().ServeHTTP(exchange, httptest.NewRequest(http.MethodGet, "/auth/subscriber?token="+url.QueryEscape(token), nil))
	if exchange.Code != http.StatusSeeOther || exchange.Header().Get("Location") != "/p/"+publication.Slug {
		t.Fatalf("subscriber exchange = %d %q: %s", exchange.Code, exchange.Header().Get("Location"), exchange.Body.String())
	}
	cookies := exchange.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "insider_session" {
		t.Fatalf("subscriber exchange did not create a session: %#v", cookies)
	}

	articleRequest := httptest.NewRequest(http.MethodGet, "/articles/"+publication.Slug, nil)
	articleRequest.AddCookie(cookies[0])
	article := httptest.NewRecorder()
	server.Routes().ServeHTTP(article, articleRequest)
	if article.Code != http.StatusOK || !strings.Contains(article.Body.String(), "subscriber-tail-marker") {
		t.Fatalf("subscriber article was not fully readable: %d %s", article.Code, article.Body.String())
	}
}

func TestEmailSubscriberLinkNeverGrantsMemberAccess(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	store := NewMemoryStore(publication)
	subscriber := activateTestSubscriber(t, store)
	secret := []byte("subscriber-link-secret")
	server := NewServer(ServerConfig{
		BaseURL: "http://example.test", TrackingSecret: secret,
	}, store, log.New(io.Discard, "", 0))

	exchange := httptest.NewRecorder()
	token := signedSubscriberLink(secret, subscriberLinkArticle, subscriber.ID, publication.ID, time.Now().UTC().Add(time.Hour))
	server.Routes().ServeHTTP(exchange, httptest.NewRequest(http.MethodGet, "/auth/subscriber?token="+url.QueryEscape(token), nil))
	if exchange.Code != http.StatusSeeOther || exchange.Header().Get("Location") != "/p/"+publication.Slug {
		t.Fatalf("member exchange = %d %q", exchange.Code, exchange.Header().Get("Location"))
	}
	for _, cookie := range exchange.Result().Cookies() {
		if cookie.Name == "insider_session" && cookie.Value != "" {
			t.Fatal("subscriber link created a session for member-only content")
		}
	}
}

func TestEmailSubscriberLinkRequiresOneOfTheCampaignStreamsToRemainActive(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessSubscribers
	publication.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	store := NewMemoryStore(publication)
	subscriber := activateTestSubscriber(t, store) // activates Last Week in Bitcoin only
	secret := []byte("subscriber-link-secret")
	server := NewServer(ServerConfig{BaseURL: "http://example.test", TrackingSecret: secret}, store, log.New(io.Discard, "", 0))

	exchange := httptest.NewRecorder()
	token := signedSubscriberLink(secret, subscriberLinkArticle, subscriber.ID, publication.ID, time.Now().UTC().Add(time.Hour))
	server.Routes().ServeHTTP(exchange, httptest.NewRequest(http.MethodGet, "/auth/subscriber?token="+url.QueryEscape(token), nil))
	if exchange.Code != http.StatusSeeOther || !strings.HasPrefix(exchange.Header().Get("Location"), "/?notice=") {
		t.Fatalf("unrelated stream granted access: %d %q", exchange.Code, exchange.Header().Get("Location"))
	}
	for _, cookie := range exchange.Result().Cookies() {
		if cookie.Name == "insider_session" && cookie.Value != "" {
			t.Fatal("unrelated stream created a subscriber session")
		}
	}
}

func activateTestSubscriber(t *testing.T, store *MemoryStore) *Subscriber {
	t.Helper()
	subscriber, err := store.GetOrCreateSubscriber(context.Background(), "subscriber@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	preferences[0].Status = SubscriptionSubscribed
	if err := store.SaveSubscriberPreferences(context.Background(), subscriber.ID, preferences, nil, "test", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	subscriber, _ = store.SubscriberByID(context.Background(), subscriber.ID)
	return subscriber
}

func between(value, start, end string) string {
	index := strings.Index(value, start)
	if index < 0 {
		return ""
	}
	value = value[index+len(start):]
	index = strings.Index(value, end)
	if index < 0 {
		return ""
	}
	return value[:index]
}

func TestThirdPartyEmbedsLoadOnlyOnAnAccessibleArticle(t *testing.T) {
	publication := testPublication()
	publication.Markdown = `[View post](https://x.com/bitcoinoptech/status/1234567890 "x-embed")

[Watch video](https://youtu.be/M7lc1UVf-VE "youtube-embed")`
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	store := NewMemoryStore(publication)
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev", TrackingSecret: []byte("secret")}, store, log.New(io.Discard, "", 0))
	testServer := httptest.NewServer(server.Routes())
	defer testServer.Close()

	articleResponse, err := http.Get(testServer.URL + "/articles/" + publication.Slug)
	if err != nil {
		t.Fatal(err)
	}
	articleBody, _ := io.ReadAll(articleResponse.Body)
	articleResponse.Body.Close()
	if !strings.Contains(string(articleBody), `https://platform.twitter.com/widgets.js`) {
		t.Fatalf("article is missing the X widget loader: %s", articleBody)
	}
	if !strings.Contains(string(articleBody), `https://www.youtube-nocookie.com/embed/M7lc1UVf-VE`) {
		t.Fatalf("article is missing the YouTube player: %s", articleBody)
	}

	homeResponse, err := http.Get(testServer.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	homeBody, _ := io.ReadAll(homeResponse.Body)
	homeResponse.Body.Close()
	if strings.Contains(string(homeBody), `https://platform.twitter.com/widgets.js`) {
		t.Fatal("the X widget loader was included on a page without an embed")
	}

	publication.Access = AccessMembers
	if err := store.Save(articleResponse.Request.Context(), publication); err != nil {
		t.Fatal(err)
	}
	gatedResponse, err := http.Get(testServer.URL + "/articles/" + publication.Slug)
	if err != nil {
		t.Fatal(err)
	}
	gatedBody, _ := io.ReadAll(gatedResponse.Body)
	gatedResponse.Body.Close()
	if strings.Contains(string(gatedBody), `https://platform.twitter.com/widgets.js`) {
		t.Fatal("the X widget loader was included when the embedded content was gated")
	}
	if strings.Contains(string(gatedBody), `youtube-nocookie.com`) {
		t.Fatal("the YouTube player was included when the embedded content was gated")
	}
}

func TestMemberArticleResponseContainsOnlyServerRenderedPreview(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	words := make([]string, 100)
	for index := range words {
		words[index] = fmt.Sprintf("paidword%03d", index+1)
	}
	publication.Markdown = "## Opening\n\n" + strings.Join(words, " ") + `

![private media](https://private.example/member-audio.mp3 "audio")`
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	store := NewMemoryStore(publication)
	server := NewServer(ServerConfig{
		BaseURL:            "http://example.test",
		BitcoinPlusPlus:    "https://btcpp.dev",
		TrackingSecret:     []byte("secret"),
		DemoMode:           true,
		ArticlePurchaseURL: "https://btcpp.dev/insider/purchase",
	}, store, log.New(io.Discard, "", 0))
	testServer := httptest.NewServer(server.Routes())
	defer testServer.Close()

	response, err := http.Get(testServer.URL + "/articles/" + publication.Slug)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	page := string(body)
	if !strings.Contains(page, "paidword015") || strings.Contains(page, "paidword016") || strings.Contains(page, "paidword100") {
		t.Fatalf("member preview crossed its server-side boundary: %s", page)
	}
	if strings.Contains(page, "member-audio.mp3") || !strings.Contains(page, `class="member-preview"`) {
		t.Fatalf("member preview leaked media or missed its paywall: %s", page)
	}
	if !strings.Contains(page, "/checkout?article="+url.QueryEscape(publication.Slug)) || !strings.Contains(page, "Unlock this article") {
		t.Fatalf("member preview is missing one-time purchase handoff: %s", page)
	}
	if got := response.Header.Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := response.Header.Get("Vary"); got != "Cookie" {
		t.Fatalf("Vary = %q", got)
	}

	jar, _ := cookiejar.New(nil)
	memberClient := &http.Client{Jar: jar}
	login, err := memberClient.Get(testServer.URL + "/auth/demo")
	if err != nil {
		t.Fatal(err)
	}
	login.Body.Close()
	response, err = memberClient.Get(testServer.URL + "/articles/" + publication.Slug)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	page = string(body)
	if !strings.Contains(page, "paidword100") || strings.Contains(page, `class="member-preview"`) {
		t.Fatalf("active member did not receive the full article: %s", page)
	}

	entitledCookie := httptest.NewRecorder()
	server.sessions.Create(entitledCookie, &User{EntitledPublicationIDs: []string{publication.ID}})
	entitledRequest := httptest.NewRequest(http.MethodGet, "/articles/"+publication.Slug, nil)
	entitledRequest.AddCookie(entitledCookie.Result().Cookies()[0])
	entitledResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(entitledResponse, entitledRequest)
	if !strings.Contains(entitledResponse.Body.String(), "paidword100") || strings.Contains(entitledResponse.Body.String(), `class="member-preview"`) {
		t.Fatalf("one-time entitlement did not unlock the full article: %s", entitledResponse.Body.String())
	}
}
