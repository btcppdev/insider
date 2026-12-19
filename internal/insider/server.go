package insider

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/btcppdev/insider/internal/emaildirectory"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed web/templates/*.tmpl web/static/*
var webFiles embed.FS

type ServerConfig struct {
	X                          XConfig
	YouTube                    YouTubeConfig
	XUserAccessToken           string
	CommerceManagementEndpoint string
	RecurringMembershipEnabled bool
	LegacyCheckoutDisabled     bool
	EmailDirectoryToken        string
	BaseURL                    string
	BitcoinPlusPlus            string
	OAuth                      OAuthConfig
	TrackingSecret             []byte
	DemoMode                   bool
	PodcastArtwork             string
	PublishWebhook             string
	PublishToken               string
	EditorialTimezone          string
	TipEndpoint                string
	TipToken                   string
	ArticlePurchaseURL         string
	CommerceCheckoutEndpoint   string
	CommerceToken              string
	CommerceFulfillmentToken   string
	AccountEventsToken         string
	MailerEndpoint             string
	MailerSecret               string
	MailerFrom                 string
	MailerDomain               string
	ProjectionEndpoint         string
	ProjectionToken            string
	AssetStorage               AssetStorage
	MaxAssetBytes              int64
	NostrSigner                NostrSigner
	NostrPublisher             NostrEventPublisher
}

type Server struct {
	xAuthorization    *XAuthorization
	youtube           *YouTubePublisher
	directory         *emaildirectory.Client
	config            ServerConfig
	store             Store
	sessions          *SessionManager
	publisher         *Publisher
	httpClient        *http.Client
	logger            *log.Logger
	assets            AssetStorage
	maxAssetBytes     int64
	location          *time.Location
	workerID          string
	contextLinkMu     sync.Mutex
	contextLinks      map[string]contextLinkCacheEntry
	socialCards       *socialCardCache
	authorProfiles    *authorProfileCache
	nostrSigner       NostrSigner
	nostrPublisher    NostrEventPublisher
	transactionalWake chan struct{}
	xStagingWake      chan struct{}
	nostrSigning      nostrSigningCoordinator
}

type pageData struct {
	Search              *searchPage
	InfoPage            string
	Reach               *reachPage
	ReachToken          string
	ReachKind           string
	Archive             *archivePage
	Sections            []archiveSection
	Funnel              *funnelPage
	FunnelToken         string
	FunnelKind          string
	SignInURL           string
	ReaderCheckout      *readerCheckoutPage
	XArticlePreview     *xArticlePreview
	XConnection         *XConnection
	XConfigured         bool
	XMediaUploads       bool
	XUsername           string
	PodcastDesk         *podcastDesk
	PodcastShow         *PodcastShow
	StoryBoard          *storyBoardPage
	Story               *StoryCard
	Studio              *studioPage
	DeleteDraftHasXCopy bool
	StudioSection       string
	Calendar            *publicationCalendar
	DigestSchedules     []digestScheduleView
	YouTubeConnection   *YouTubeConnection
	YouTubeConfigured   bool
	YouTubeChannelID    string
	BillingResult       *billingResult
	ServiceClosesAt     *time.Time
	ServiceClosed       bool
	Title               string
	Description         string
	CanonicalURL        string
	Social              *socialMetadata
	BodyClass           string
	User                *User
	CSRF                string
	Year                int
	Notice              string
	Query               string
	Publication         *Publication
	Publications        []*Publication
	LeadPublication     *Publication
	SecondaryStories    []*Publication
	TickerPublications  []*Publication
	HomepageVideo       *homepageVideo
	EditionDate         string
	Recommendations     []*Publication
	ContextLinks        []articleContextLink
	Deliveries          []*Delivery
	Stats               PublicationStats
	EmailPreview        template.HTML
	FormError           string
	SubscribeURL        string
	SubscribeStream     string
	SubscribeLabel      string
	MembershipURL       string
	DemoMode            bool
	AssetUploads        bool
	AssetUploadLimit    string
	HasXEmbeds          bool
	TipsEnabled         bool
	TipTotalsEnabled    bool
	ArticlePreview      bool
	ArticleAccess       AccessLevel
	AccessLabel         string
	AccessExplanation   string
	PreviewBoundary     string
	ArticlePurchaseURL  string
	OpenAccessCampaign  *OpenAccessCampaign
	OpenAccessCheckout  bool
	CheckoutRequestID   string
	CheckoutExpiresAt   string
	ViewerIsMember      bool
	ArticleGift         *GiftLink
	MemberGifts         *MemberGiftAllowance
	GiftSharingEnabled  bool
	GiftPage            *giftPage
	EarningsPreference  *AuthorEarningsPreference
	TipSharePage        *tipSharePage
	TipEarnings         *tipEarnings
	TipEarningsError    string
	EditorialTimezone   string
	BitcoinPlusPlusURL  string
	MarkdownDigest      string
	MarkdownURL         string
	NostrSigning        *NostrSigning
	NostrSigningActive  bool
	NostrSigningCurrent bool
	NostrConfigured     bool
	PreferencePage      *subscriberPreferencePage
	SubscriptionRequest *subscriptionRequestPage
	CheckoutSignup      *checkoutSignupPage
	Account             *accountPage
	Receipt             *Receipt
	ContributorOptions  []Author
	ContributorError    string
	HasPendingRevision  bool
	CanonicalStatus     PublicationStatus
	AccessGrantPage     *accessGrantPage
	TemplatePage        *templatePage
	DraftReviewPage     *draftReviewPage
	EditorReview        *editorReview
	OpenSuggestions     int
	SuggestionOnly      bool
	ReviewLocked        bool
}

type homepageVideo struct {
	Publication *Publication
	DirectURL   string
	MIMEType    string
	EmbedURL    string
	ManualURL   string
	WatchURL    string
}

func NewServer(config ServerConfig, store Store, logger *log.Logger) *Server {
	secure := strings.HasPrefix(config.BaseURL, "https://")
	maximum := config.MaxAssetBytes
	if maximum <= 0 {
		maximum = DefaultMaxAssetBytes
	}
	timezone := strings.TrimSpace(config.EditorialTimezone)
	if timezone == "" {
		timezone = "America/Chicago"
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		logger.Printf("invalid editorial timezone %q; using UTC: %v", timezone, err)
		timezone, location = "UTC", time.UTC
	}
	config.EditorialTimezone = timezone
	server := &Server{config: config, store: store, sessions: NewSessionManager(secure), httpClient: &http.Client{Timeout: 15 * time.Second}, logger: logger, assets: config.AssetStorage, maxAssetBytes: maximum, location: location, workerID: "insider-" + randomID(), contextLinks: make(map[string]contextLinkCacheEntry), nostrSigner: config.NostrSigner, nostrPublisher: config.NostrPublisher, transactionalWake: make(chan struct{}, 1), xStagingWake: make(chan struct{}, 1)}
	server.sessions.UserAllowed = server.sessionUserAllowed
	server.sessions.oauth, server.sessions.httpClient = config.OAuth, server.httpClient
	server.socialCards = newSocialCardCache()
	server.authorProfiles = newAuthorProfileCache()
	if persistence, ok := store.(sessionPersistence); ok {
		server.sessions.persistence = persistence
	}
	if config.EmailDirectoryToken != "" {
		server.directory = &emaildirectory.Client{BaseURL: config.BitcoinPlusPlus, Token: config.EmailDirectoryToken, Service: "insider"}
	}
	server.publisher = &Publisher{DirectoryAllowed: server.directoryAllowed, MailerJobAllowed: store.MailerJobAllowed, BaseURL: config.BaseURL, WebhookURL: config.PublishWebhook, WebhookToken: config.PublishToken, Mailer: &DirectMailer{Endpoint: config.MailerEndpoint, Secret: config.MailerSecret, From: config.MailerFrom, Domain: config.MailerDomain, HTTP: server.httpClient}, HTTPClient: server.httpClient}
	server.publisher.MergeMailerResults = store.MergeMailerResults
	if youtubeStore, ok := store.(YouTubeStore); ok {
		server.youtube = &YouTubePublisher{Config: config.YouTube, Store: youtubeStore, ReadChunk: server.youtubeSourceChunk}
		server.publisher.YouTube = server.youtube
	}
	if xStore, ok := store.(XPostStore); ok && config.XUserAccessToken != "" {
		server.publisher.X = &XPublisher{Token: config.XUserAccessToken, Store: xStore, HTTP: server.httpClient, CoverImage: server.socialCover}
	}
	if connectionStore, ok := store.(XConnectionStore); ok && config.X.Enabled() {
		server.xAuthorization = &XAuthorization{Config: config.X, Store: connectionStore, HTTP: server.httpClient}
		if xStore, ok := store.(XPostStore); ok {
			server.publisher.X = &XPublisher{Store: xStore, HTTP: server.httpClient, CoverImage: server.socialCover, TokenSource: func(ctx context.Context) (string, error) { return server.xAuthorization.access(ctx, true) }}
		}
	}
	return server
}

func (server *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFiles, "web/static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, static, "favicon.ico")
	})
	if local, ok := server.assets.(*LocalAssetStorage); ok {
		mux.Handle("GET /media/", http.StripPrefix("/media/", cacheAssets(local.Handler())))
	}
	mux.HandleFunc("GET /", server.home)
	mux.HandleFunc("GET /healthz", server.health)
	mux.HandleFunc("GET /api/tip-totals", server.tipTotals)
	mux.HandleFunc("GET /search", server.search)
	mux.HandleFunc("GET /write-for-us", server.publicInfo)
	mux.HandleFunc("GET /support", server.publicInfo)
	mux.HandleFunc("GET /advertise", server.publicInfo)
	mux.HandleFunc("GET /archive", server.archive)
	mux.HandleFunc("GET /sections", server.sectionSearch)
	mux.HandleFunc("GET /sections/{section}", server.sectionSearch)
	mux.HandleFunc("GET /authors", server.archive)
	mux.HandleFunc("GET /authors/{author}", server.archive)
	mux.HandleFunc("GET /podcasts", server.podcasts)
	mux.HandleFunc("GET /social/site.jpg", server.siteSocialCard)
	mux.HandleFunc("GET /p/{slug}/social.jpg", server.publicationSocialCard)
	mux.HandleFunc("GET /article-headers/{file}", server.articleHeader)
	mux.HandleFunc("GET /p/{slug}/source.md", server.articleMarkdown)
	mux.HandleFunc("GET /p/{slug}", server.article)
	mux.HandleFunc("GET /articles/{slug}", server.article)
	mux.HandleFunc("POST /api/articles/{slug}/tips", server.createTip)
	mux.HandleFunc("GET /api/articles/{slug}/funding", server.articleFunding)
	mux.HandleFunc("GET /api/tips/{id}", server.tipStatus)
	mux.HandleFunc("GET /api/tips/{id}/qr", server.tipQR)
	mux.HandleFunc("POST /p/{slug}/open-access/checkout", server.createOpenAccessCheckout)
	mux.HandleFunc("POST /p/{slug}/purchase", server.createArticlePurchaseCheckout)
	mux.HandleFunc("GET /p/{slug}/share", server.shareArticle)
	mux.HandleFunc("POST /p/{slug}/gifts/checkout", server.createGiftCheckout)
	mux.HandleFunc("POST /p/{slug}/gifts/link", server.createMemberGiftLink)
	mux.HandleFunc("GET /g/{id}/{token}", server.giftRead)
	mux.HandleFunc("POST /g/{id}/{token}/claim", server.claimGiftRead)
	mux.HandleFunc("GET /account/gifts/{id}", server.manageGiftLink)
	mux.HandleFunc("POST /api/internal/benefits/season-pass", server.seasonPassBenefit)
	mux.HandleFunc("POST /api/internal/commerce/open-access", server.openAccessFulfillment)
	mux.HandleFunc("POST /api/internal/commerce/subscription-state", server.billingLifecycle)
	mux.HandleFunc("POST /api/internal/account-events", server.accountEvent)
	mux.HandleFunc("GET /api/internal/account-events", server.accountEvent)
	mux.HandleFunc("GET /feed", server.articleFeed)
	mux.HandleFunc("GET /feed.xml", server.articleFeed)
	mux.HandleFunc("GET /podcast/feed.xml", server.podcastFeed)
	mux.HandleFunc("GET /podcast/artwork.jpg", server.podcastArtwork)
	mux.HandleFunc("GET /studio/podcasts", server.podcastSettings)
	mux.HandleFunc("POST /studio/podcasts", server.savePodcastSettings)
	mux.HandleFunc("POST /studio/podcasts/check", server.podcastSettings)
	mux.HandleFunc("GET /o/{token}", server.trackOpen)
	mux.HandleFunc("GET /auth/login", server.login)
	mux.HandleFunc("GET /auth/callback", server.oauthCallback)
	mux.HandleFunc("GET /auth/restart", server.restartLogin)
	mux.HandleFunc("GET /auth/subscriber", server.subscriberAccess)
	mux.HandleFunc("GET /auth/demo", server.demoLogin)
	mux.HandleFunc("POST /auth/logout", server.logout)
	mux.HandleFunc("GET /account", server.account)
	mux.HandleFunc("GET /account/membership", server.account)
	mux.HandleFunc("GET /account/billing", server.account)
	mux.HandleFunc("POST /account/membership/cancel", server.cancelMembership)
	mux.HandleFunc("GET /account/receipts/{id}", server.accountReceipt)
	mux.HandleFunc("POST /account/membership/checkout", server.createMembershipCheckout)
	mux.HandleFunc("GET /checkout", server.readerCheckout)
	mux.HandleFunc("GET /checkout/signin", server.checkoutSignIn)
	mux.HandleFunc("POST /checkout/signup", server.requestCheckoutSignup)
	mux.HandleFunc("GET /checkout/confirm", server.confirmCheckoutSignup)
	mux.HandleFunc("POST /checkout/confirm", server.confirmCheckoutSignup)
	mux.HandleFunc("POST /events/reader", server.readerFunnelEvent)
	mux.HandleFunc("GET /studio/funnel", server.readerFunnelReport)
	mux.HandleFunc("GET /studio/reach", server.reachReport)
	mux.HandleFunc("GET /studio/articles/{id}/reach", server.reachReport)
	mux.HandleFunc("POST /studio/articles/{id}/reach/x", server.refreshXReach)
	mux.HandleFunc("POST /events/article-view", server.recordArticleView)
	mux.HandleFunc("GET /checkout/pay/{request}", server.readerPayment)
	mux.HandleFunc("GET /checkout/pay/{request}/status", server.readerPaymentStatus)
	mux.HandleFunc("GET /checkout/complete", server.checkoutComplete)
	mux.HandleFunc("GET /checkout/access", server.checkoutAccess)
	mux.HandleFunc("POST /demo/subscribe", server.demoSubscribe)
	mux.HandleFunc("POST /subscribe", server.requestSubscription)
	mux.HandleFunc("GET /subscriptions/confirm", server.confirmSubscription)
	mux.HandleFunc("POST /unsubscribe/{token}", server.oneClickUnsubscribe)
	mux.HandleFunc("GET /unsubscribe/{token}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Allow", "POST")
		http.Error(w, "Unsubscribe requires an explicit POST request.", http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("GET /preferences/{token}", server.subscriberPreferences)
	mux.HandleFunc("POST /preferences/{token}", server.updateSubscriberPreferences)
	mux.HandleFunc("GET /studio", server.studio)
	mux.HandleFunc("GET /studio/templates", server.templatesPage)
	mux.HandleFunc("GET /studio/templates/{id}", server.templatesPage)
	mux.HandleFunc("POST /studio/templates", server.saveTemplateForm)
	mux.HandleFunc("POST /studio/templates/from-editor", server.saveEditorAsTemplate)
	mux.HandleFunc("POST /studio/templates/{id}", server.saveTemplateForm)
	mux.HandleFunc("POST /studio/templates/{id}/draft", server.newTemplateDraft)
	mux.HandleFunc("GET /studio/calendar", server.calendar)
	mux.HandleFunc("GET /studio/calendar/publications/{id}", server.calendarPublication)
	mux.HandleFunc("POST /studio/calendar/publications/{id}", server.saveCalendarPublication)
	mux.HandleFunc("GET /studio/calendar/digests/{stream}", server.calendarDigest)
	mux.HandleFunc("POST /studio/calendar/digests/{stream}", server.saveCalendarDigest)
	mux.HandleFunc("GET /studio/board", server.storyBoard)
	mux.HandleFunc("GET /studio/board/new", server.storyDetails)
	mux.HandleFunc("GET /studio/board/{id}", server.storyDetails)
	mux.HandleFunc("POST /studio/board", server.saveStoryForm)
	mux.HandleFunc("POST /studio/board/{id}", server.saveStoryForm)
	mux.HandleFunc("POST /studio/board/{id}/draft", server.createStoryDraftForm)
	mux.HandleFunc("POST /studio/board/{id}/move", server.moveStoryForm)
	mux.HandleFunc("GET /studio/digests", server.digestSettings)
	mux.HandleFunc("POST /studio/digests", server.saveDigestSettings)
	mux.HandleFunc("POST /studio/digests/{id}/cancel", server.cancelDigest)
	mux.HandleFunc("GET /studio/youtube", server.youtubeSettings)
	mux.HandleFunc("GET /studio/x", server.xSettings)
	mux.HandleFunc("POST /studio/x/connect", server.connectX)
	mux.HandleFunc("POST /studio/x/check", server.checkXConnection)
	mux.HandleFunc("POST /studio/x/publishing", server.setXPublishing)
	mux.HandleFunc("POST /studio/x/disconnect", server.disconnectX)
	mux.HandleFunc("GET /auth/x/callback", server.xCallback)
	mux.HandleFunc("POST /studio/youtube/connect", server.connectYouTube)
	mux.HandleFunc("POST /studio/youtube/disconnect", server.disconnectYouTube)
	mux.HandleFunc("GET /auth/youtube/callback", server.youtubeCallback)
	mux.HandleFunc("GET /studio/earnings", server.earningsSettings)
	mux.HandleFunc("POST /studio/earnings", server.updateEarningsSettings)
	mux.HandleFunc("GET /studio/settings/tips", server.tipShareSettings)
	mux.HandleFunc("POST /studio/settings/tips", server.saveTipShareSettings)
	mux.HandleFunc("GET /studio/articles/{id}/tip-shares", server.tipShareSettings)
	mux.HandleFunc("POST /studio/articles/{id}/tip-shares", server.saveTipShareSettings)
	mux.HandleFunc("GET /studio/access", server.accessGrants)
	mux.HandleFunc("POST /studio/access", server.createAccessGrant)
	mux.HandleFunc("POST /studio/access/{id}/revoke", server.revokeAccessGrant)
	mux.HandleFunc("GET /studio/articles/new", server.newPublication)
	mux.HandleFunc("GET /studio/schedule/resolve", server.resolveSchedule)
	mux.HandleFunc("POST /studio/articles", server.createPublication)
	mux.HandleFunc("GET /studio/articles/{id}/edit", server.withPublicationAccess(server.editPublication))
	mux.HandleFunc("GET /studio/articles/{id}/delete", server.withPublicationAccess(server.deleteDraft))
	mux.HandleFunc("POST /studio/articles/{id}/delete", server.withPublicationAccess(server.deleteDraft))
	mux.HandleFunc("GET /studio/articles/{id}/reviews", server.withPublicationAccess(server.draftReviewPage))
	mux.HandleFunc("POST /studio/articles/{id}/reviews", server.withPublicationAccess(server.draftReviewAction))
	mux.HandleFunc("POST /studio/articles/{id}/changes", server.withPublicationAccess(server.draftChangesPreview))
	mux.HandleFunc("POST /studio/articles/{id}", server.withPublicationAccess(server.updatePublication))
	mux.HandleFunc("POST /studio/articles/{id}/publish", server.withPublicationAccess(server.publishPublication))
	mux.HandleFunc("POST /studio/articles/{id}/nostr-signing", server.withPublicationAccess(server.beginNostrSigning))
	mux.HandleFunc("GET /studio/articles/{id}/nostr-signing", server.withPublicationAccess(server.nostrSigningStatus))
	mux.HandleFunc("GET /studio/articles/{id}/x-draft", server.withPublicationAccess(server.xArticleDraftStatus))
	mux.HandleFunc("POST /studio/articles/{id}/open-access", server.withPublicationAccess(server.configureOpenAccessCampaign))
	mux.HandleFunc("POST /studio/articles/{id}/deliveries/{destination}/cancel", server.withPublicationAccess(server.cancelDelivery))
	mux.HandleFunc("GET /studio/articles/{id}/email", server.withPublicationAccess(server.previewEmail))
	mux.HandleFunc("GET /studio/articles/{id}/social.jpg", server.withPublicationAccess(server.previewSocialCard))
	mux.HandleFunc("POST /studio/articles/{id}/email/test", server.withPublicationAccess(server.sendEmailTest))
	mux.HandleFunc("POST /studio/articles/{id}/review", server.withPublicationAccess(server.reviewRevision))
	mux.HandleFunc("POST /studio/markdown/preview", server.previewMarkdown)
	mux.HandleFunc("POST /studio/articles/source.md", server.editorMarkdown)
	mux.HandleFunc("POST /studio/articles/{id}/source.md", server.editorMarkdown)
	mux.HandleFunc("POST /studio/assets/prepare", server.prepareAssetUpload)
	mux.HandleFunc("PUT /studio/assets/local/{key...}", server.putLocalAsset)
	api := server.editorialAPIRoutes()
	return server.securityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1" || strings.HasPrefix(r.URL.Path, "/api/v1/") {
			api.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func (server *Server) StartScheduler(ctx context.Context) {
	go server.runReachCleanup(ctx)
	go server.runFunnelCleanup(ctx)
	go server.runXArticleStaging(ctx)
	if !server.config.DemoMode {
		go server.runServiceClosure(ctx)
	}
	go server.runSessionCleanup(ctx)
	go server.runAccountDeletionRecovery(ctx)
	go server.runCampaignReports(ctx)
	server.publishDue(ctx)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-server.transactionalWake:
			if err := server.processEmailDirectory(ctx); err != nil {
				server.logger.Printf("email directory sync failed: %v", err)
			}
			server.processMailerErasures(ctx, 100)
			server.processMailerSuppressions(ctx, 100)
			server.processTransactionalEmails(ctx, 100)
		case <-ticker.C:
			server.publishDue(ctx)
		}
	}
}

func (server *Server) publishDue(ctx context.Context) {
	items, err := server.store.PublishDue(ctx, time.Now().UTC(), 50)
	if err != nil {
		server.logger.Printf("publish scheduled publications: %v", err)
		return
	}
	for _, publication := range items {
		if publication.Status == StatusPublished {
			server.logger.Printf("publication %s is live with a durable delivery outbox", publication.ID)
		}
	}
	if err := server.store.GenerateWeeklyDigests(ctx, time.Now().UTC(), server.config.BaseURL); err != nil {
		server.logger.Printf("generate weekly digests: %v", err)
	}
	configured := server.publisher.ConfiguredDestinations()
	if server.xAuthorization != nil {
		if connection, err := server.xAuthorization.Store.XConnection(ctx); err == nil && connection.PublishingEnabled && !connection.ReconnectRequired && strings.EqualFold(connection.Username, server.config.X.Username) {
			configured = append(configured, DestinationX)
		}
	}
	if server.youtube != nil && server.youtube.Config.Enabled() {
		if connection, err := server.youtube.Store.YouTubeConnection(ctx); err == nil && connection.ChannelID == server.youtube.Config.ChannelID {
			configured = append(configured, DestinationYouTube)
		}
	}
	if server.nostrPublisher != nil {
		configured = append(configured, DestinationNostr)
	}
	if err := server.store.RequeueWaitingDeliveries(ctx, configured); err != nil {
		server.logger.Printf("requeue configured destinations: %v", err)
	}
	if err := server.processEmailDirectory(ctx); err != nil {
		server.logger.Printf("email directory sync failed: %v", err)
	}
	server.processMailerErasures(ctx, 100)
	server.processMailerSuppressions(ctx, 100)
	server.processSubscriberProjections(ctx, 100)
	server.processTransactionalEmails(ctx, 100)
	server.processDeliveries(ctx, 100)
}

func (server *Server) processDeliveries(ctx context.Context, maximum int) {
	processed := 0
	for processed < maximum {
		// Claim just before processing: video chunks can take most of a lease.
		limit := 1
		if remaining := maximum - processed; remaining < limit {
			limit = remaining
		}
		deliveries, err := server.store.ClaimDeliveries(ctx, server.workerID, time.Now().UTC(), 2*time.Minute, limit)
		if err != nil {
			server.logger.Printf("claim publication deliveries: %v", err)
			return
		}
		if len(deliveries) == 0 {
			return
		}
		for _, delivery := range deliveries {
			server.processDelivery(ctx, delivery)
			processed++
		}
	}
}

func (server *Server) processDelivery(ctx context.Context, delivery *Delivery) {
	closure, closureErr := server.store.ServiceClosure(ctx)
	if closureErr != nil {
		server.logger.Printf("check closure before delivery: %v", closureErr)
		return
	}
	if closureEffective(closure, time.Now()) {
		if err := server.store.ReconcileClosureDeliveries(ctx, time.Now()); err != nil {
			server.logger.Printf("cancel closed deliveries: %v", err)
		}
		return
	}
	publication, err := server.store.GetByID(ctx, delivery.PublicationID)
	result := DeliveryResult{}
	if err == nil {
		if delivery.Destination == DestinationNostr {
			result, err = server.deliverNostr(ctx, publication, delivery)
		} else if delivery.Destination == DestinationEmail {
			var audience *CampaignAudience
			if server.publisher.Mailer == nil || server.publisher.Mailer.Validate() != nil {
				err = ErrDestinationNotConfigured
			} else {
				audience, err = server.freezeCampaignAudience(ctx, publication, delivery)
			}
			if err == nil {
				payload, marshalErr := json.Marshal(server.publisher.campaignPayload(publication, delivery, audience, server.config.TrackingSecret))
				err = marshalErr
				if err == nil {
					delivery.Payload, err = server.store.FreezeEmailPayload(ctx, delivery, payload)
				}
				if err == nil {
					result, err = server.publisher.DeliverCampaign(ctx, publication, delivery, audience, server.config.TrackingSecret)
				}
			}
		} else {
			result, err = server.publisher.Deliver(ctx, publication, delivery)
		}
	}
	if len(result.Payload) > 0 {
		delivery.Payload = append([]byte(nil), result.Payload...)
	}
	now := time.Now().UTC()
	if result.ExternalID != "" {
		delivery.ExternalID = result.ExternalID
	}
	switch {
	case errors.Is(err, errYouTubePending):
		delivery.Status = DeliveryPending
		delivery.LastError = ""
		delivery.AvailableAt = now.Add(15 * time.Second)
	case errors.Is(err, errYouTubeReview):
		delivery.Status = DeliveryNeedsReview
		delivery.LastError = err.Error()
	case err == nil:
		delivery.Status = DeliveryPublished
		if delivery.Destination == DestinationEmail {
			delivery.Status = DeliveryAccepted
		}
		delivery.ExternalID = result.ExternalID
		delivery.LastError = ""
		if delivery.Status == DeliveryPublished {
			delivery.CompletedAt = &now
		}
	case errors.Is(err, ErrDestinationNotConfigured):
		delivery.Status = DeliveryWaitingConfig
		delivery.LastError = err.Error()
	case errors.Is(err, ErrDeliveryUncertain):
		delivery.Status = DeliveryNeedsReview
		delivery.LastError = err.Error()
	case err != nil:
		delivery.Status = DeliveryFailed
		delivery.LastError = err.Error()
		delivery.AvailableAt = now.Add(deliveryRetryDelay(delivery.Attempts))
	}
	if err := server.store.UpdateDelivery(ctx, delivery); err != nil && !errors.Is(err, ErrNotFound) {
		server.logger.Printf("complete %s delivery for %s: %v", delivery.Destination, delivery.PublicationID, err)
		return
	}
	if delivery.Destination == DestinationEmail && delivery.Status == DeliveryAccepted {
		if err := server.store.SetRecipientCount(ctx, delivery.PublicationID, result.RecipientCount); err != nil {
			server.logger.Printf("record campaign recipient count for %s: %v", delivery.PublicationID, err)
		}
	}
}

func deliveryRetryDelay(attempt int) time.Duration {
	delay := 30 * time.Second
	for current := 1; current < attempt && delay < 6*time.Hour; current++ {
		delay *= 2
	}
	if delay > 6*time.Hour {
		return 6 * time.Hour
	}
	return delay
}

func (server *Server) home(w http.ResponseWriter, r *http.Request) {
	items, err := server.store.List(r.Context(), false)
	if err != nil {
		server.internalError(w, err)
		return
	}
	lead, video, secondary := homepageSections(items, time.Now().UTC())
	server.render(w, r, "home.tmpl", pageData{
		Title:       "bitcoin++ Insider Edition — Bitcoin news, analysis & interviews",
		Description: "Independent Bitcoin news, technical deep dives, developer interviews, and podcasts from bitcoin++.", BodyClass: "home-page",
		Publications: firstPublications(items, 6), LeadPublication: lead, HomepageVideo: video, SecondaryStories: secondary, Sections: archiveSections(items),
		TickerPublications: firstPublications(items, 8), EditionDate: time.Now().In(server.location).Format("Monday, January 2, 2006"),
		Social: server.socialMetadata(nil),
		Notice: r.URL.Query().Get("notice"),
	})
}

func homepageSections(items []*Publication, now time.Time) (*Publication, *homepageVideo, []*Publication) {
	var lead *Publication
	var video *homepageVideo
	for _, publication := range items {
		if publication == nil || publication.Status != StatusPublished {
			continue
		}
		if lead == nil && publication.Kind != KindVideo {
			lead = publication
		}
		if video == nil && publication.Kind == KindVideo && publication.EffectiveAccess(now) == AccessPublic {
			video = homepageVideoFor(publication)
		}
	}
	if lead == nil && len(items) > 0 {
		lead = items[0]
	}
	secondary := make([]*Publication, 0, 3)
	for _, publication := range items {
		if publication == nil || publication == lead || (video != nil && publication == video.Publication) {
			continue
		}
		secondary = append(secondary, publication)
		if len(secondary) == 3 {
			break
		}
	}
	return lead, video, secondary
}

func homepageVideoFor(publication *Publication) *homepageVideo {
	if publication == nil {
		return nil
	}
	result := &homepageVideo{Publication: publication}
	if publication.Media != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(publication.Media.MIMEType)), "video/") {
		if mediaURL := safeMediaURL(publication.Media.URL); mediaURL != "" {
			result.DirectURL = mediaURL
			result.MIMEType = publication.Media.MIMEType
			return result
		}
	}
	watchURL, embedURL := firstYouTubeEmbed(publication.Markdown)
	if embedURL == "" {
		return nil
	}
	result.WatchURL = watchURL
	result.ManualURL = embedURL + "?playsinline=1&rel=0"
	result.EmbedURL = embedURL + "?autoplay=1&mute=1&playsinline=1&rel=0"
	return result
}

func firstPublications(items []*Publication, maximum int) []*Publication {
	if maximum <= 0 || maximum >= len(items) {
		return items
	}
	return items[:maximum]
}

func (server *Server) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func (server *Server) article(w http.ResponseWriter, r *http.Request) {
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	markdownDigest := MarkdownDigest(publication.Markdown)
	social := server.socialMetadata(publication)
	user, _ := server.sessions.Current(r)
	now := time.Now().UTC()
	effectiveAccess := publication.EffectiveAccess(now)
	accessLabel := publication.AccessLabel(now)
	accessExplanation := publication.AccessExplanation(now)
	articlePreview := false
	canRead := user.CanRead(publication, now)
	viewerIsMember := user.IsMember()
	if user != nil && strings.TrimSpace(user.PersonID) != "" {
		viewerIsMember, err = server.store.HasMembershipAccess(r.Context(), user.PersonID, now)
		if err == nil && !canRead {
			canRead, err = server.store.HasPaidAccess(r.Context(), user.PersonID, publication.ID, now)
		}
		if err != nil {
			server.internalError(w, err)
			return
		}
	}
	closure, err := server.store.ServiceClosure(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	if closureEffective(closure, now) && publication.EffectiveAccess(now) != AccessPublic {
		canRead = false
		viewerIsMember = false
	}
	if !canRead {
		clone := clonePublication(publication)
		clone.HTML = string(RenderMemberPreview(publication.Markdown, MemberPreviewPercent))
		clone.Markdown = ""
		clone.Media = nil
		publication = clone
		articlePreview = true
	} else {
		publication.HTML = string(RenderMarkdown(publication.Markdown))
		publication.HTML = omitImportedCoverDuplicate(publication.HTML, publication.CoverURL)
	}
	if effectiveAccess != AccessPublic {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Vary", "Cookie")
		w.Header().Set("X-Robots-Tag", "noarchive")
	}
	recommendations, _ := Recommend(r.Context(), server.store, publication, 3)
	contextLinks := server.articleContextLinks(r.Context(), publication.HTML)
	openAccessCampaign, campaignErr := server.store.OpenAccessCampaign(r.Context(), publication.ID)
	if campaignErr != nil && !errors.Is(campaignErr, ErrNotFound) {
		server.internalError(w, campaignErr)
		return
	}
	var articleGift *GiftLink
	var memberGifts *MemberGiftAllowance
	if effectiveAccess == AccessMembers && !closureEffective(closure, now) && len(server.config.TrackingSecret) > 0 && user != nil && user.PersonID != "" {
		allowance, allowanceErr := server.store.MemberGiftAllowance(r.Context(), user.PersonID, now)
		if allowanceErr != nil {
			server.internalError(w, allowanceErr)
			return
		}
		memberGifts = &allowance
		articleGift, err = server.articleGiftLink(r.Context(), publication.ID, user.PersonID)
		if err != nil {
			server.internalError(w, err)
			return
		}
	}
	server.render(w, r, "article.tmpl", pageData{
		Title: publication.Title, Description: publication.Dek,
		Social:       social,
		CanonicalURL: strings.TrimRight(server.config.BaseURL, "/") + "/p/" + publication.Slug,
		Publication:  publication, Recommendations: recommendations, ContextLinks: contextLinks,
		Notice:         r.URL.Query().Get("notice"),
		ArticlePreview: articlePreview, ArticleAccess: effectiveAccess, AccessLabel: accessLabel, AccessExplanation: accessExplanation, PreviewBoundary: previewBoundary(publication.Markdown),
		ArticlePurchaseURL: server.articlePurchaseURL(publication, articlePreview),
		OpenAccessCampaign: openAccessCampaign,
		ViewerIsMember:     viewerIsMember,
		ArticleGift:        articleGift,
		MemberGifts:        memberGifts,
		MarkdownDigest:     markdownDigest, MarkdownURL: "/p/" + url.PathEscape(publication.Slug) + "/source.md",
	})
}

func (server *Server) articlePurchaseURL(publication *Publication, articlePreview bool) string {
	if server.config.LegacyCheckoutDisabled {
		return ""
	}
	if !articlePreview || publication == nil || publication.EffectiveAccess(time.Now().UTC()) != AccessMembers || strings.TrimSpace(server.config.ArticlePurchaseURL) == "" {
		return ""
	}
	target, err := url.Parse(server.config.ArticlePurchaseURL)
	if err != nil || !target.IsAbs() || (target.Scheme != "http" && target.Scheme != "https") {
		server.logger.Printf("invalid article purchase URL %q", server.config.ArticlePurchaseURL)
		return ""
	}
	query := target.Query()
	query.Set("publication_id", publication.ID)
	query.Set("return_to", strings.TrimRight(server.config.BaseURL, "/")+"/p/"+publication.Slug)
	target.RawQuery = query.Encode()
	return target.String()
}

func (server *Server) podcasts(w http.ResponseWriter, r *http.Request) {
	items, err := server.store.List(r.Context(), false)
	if err != nil {
		server.internalError(w, err)
		return
	}
	episodes := make([]*Publication, 0, len(items))
	for _, publication := range items {
		if publication.Kind == KindPodcast && publication.Status == StatusPublished {
			episodes = append(episodes, publication)
		}
	}
	const title = "Podcasts · bitcoin++ Insider Edition"
	const description = "Conversations with the people building Bitcoin. Browse episodes, listen, and read the show notes."
	social := server.socialMetadata(nil)
	social.Title, social.Description, social.URL = title, description, strings.TrimRight(server.config.BaseURL, "/")+"/podcasts"
	show, err := server.podcastShow(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	server.render(w, r, "podcasts.tmpl", pageData{
		Title: title, Description: description, BodyClass: "podcast-page-body",
		Publications: episodes, Social: social, PodcastShow: &show,
	})
}

func (server *Server) podcastFeed(w http.ResponseWriter, r *http.Request) {
	items, err := server.store.List(r.Context(), false)
	if err != nil {
		server.internalError(w, err)
		return
	}
	show, err := server.podcastShow(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	feed, err := PodcastFeed(items, server.config.BaseURL, show.ArtworkURL, show)
	if err != nil {
		server.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(feed)
}

func (server *Server) articleFeed(w http.ResponseWriter, r *http.Request) {
	items, err := server.store.List(r.Context(), false)
	if err != nil {
		server.internalError(w, err)
		return
	}
	feed, lastModified, err := ArticleFeed(items, server.config.BaseURL)
	if err != nil {
		server.internalError(w, err)
		return
	}
	checksum := sha256.Sum256(feed)
	etag := `"` + hex.EncodeToString(checksum[:]) + `"`
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("ETag", etag)
	if !lastModified.IsZero() {
		w.Header().Set("Last-Modified", lastModified.Format(http.TimeFormat))
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if modifiedSince, parseErr := http.ParseTime(r.Header.Get("If-Modified-Since")); parseErr == nil && !lastModified.IsZero() && !lastModified.After(modifiedSince) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(feed)
}

func (server *Server) trackOpen(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSuffix(r.PathValue("token"), ".gif")
	publicationID, recipientHash, ok := ParseOpenTrackingToken(server.config.TrackingSecret, token)
	if ok {
		tokenHash := sha256.Sum256([]byte(token))
		agentHash := sha256.Sum256([]byte(r.UserAgent()))
		_ = server.store.RecordOpen(r.Context(), OpenEvent{RecipientHash: recipientHash, TokenHash: hex.EncodeToString(tokenHash[:]), PublicationID: publicationID, OpenedAt: time.Now().UTC(), UserAgentHash: hex.EncodeToString(agentHash[:12])})
	}
	w.Header().Set("Content-Type", "image/gif")
	w.Header().Set("Cache-Control", "no-store, private")
	_, _ = w.Write([]byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"))
}

func (server *Server) subscriberAccess(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	subscriberID, publicationID, ok := parseSignedSubscriberLink(server.config.TrackingSecret, token, subscriberLinkArticle, time.Now().UTC())
	if !ok {
		http.Redirect(w, r, "/?notice="+url.QueryEscape("That subscriber link is unavailable. Request a fresh Insider email and try again."), http.StatusSeeOther)
		return
	}
	publication, err := server.store.GetByID(r.Context(), publicationID)
	if err != nil || publication == nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	subscriber, err := server.store.SubscriberByID(r.Context(), subscriberID)
	allowed := false
	if err == nil {
		allowed, err = server.sessionUserAllowed(r.Context(), &User{SubscriberID: subscriber.ID})
	}
	if err != nil || !allowed || !subscriber.ActiveForStreams(publication.EmailStreams, time.Now().UTC()) {
		http.Redirect(w, r, "/?notice="+url.QueryEscape("That subscriber link expired or its targeted subscription is no longer active."), http.StatusSeeOther)
		return
	}
	effectiveAccess := publication.EffectiveAccess(time.Now().UTC())
	if effectiveAccess == AccessMembers {
		http.Redirect(w, r, "/p/"+url.PathEscape(publication.Slug), http.StatusSeeOther)
		return
	}
	if effectiveAccess == AccessSubscribers {
		current, _ := server.sessions.Current(r)
		user := &User{Subscriber: true, SubscriberID: subscriber.ID}
		if current != nil {
			copy := *current
			copy.Subscriber = true
			copy.SubscriberID = subscriber.ID
			user = &copy
		}
		if err := server.sessions.CreateContext(r.Context(), w, user); err != nil {
			http.Error(w, "This subscription is unavailable.", http.StatusGone)
			return
		}
	}
	http.Redirect(w, r, "/p/"+url.PathEscape(publication.Slug), http.StatusSeeOther)
}

func (server *Server) login(w http.ResponseWriter, r *http.Request) {
	server.recordFunnelAuth(w, r, "signin_started", r.URL.Query().Get("return_to"))
	if server.config.OAuth.ClientID == "" && server.config.DemoMode {
		destination := "/auth/demo"
		if returnTo := safeReturnTo(r.URL.Query().Get("return_to")); returnTo != "" {
			destination += "?return_to=" + url.QueryEscape(returnTo)
		}
		http.Redirect(w, r, destination, http.StatusSeeOther)
		return
	}
	if err := server.sessions.StartOAuth(w, r, server.config.OAuth); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	}
}

func (server *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, returnTo, err := server.sessions.CompleteOAuth(w, r, server.config.OAuth, server.httpClient)
	if err != nil {
		if errors.Is(err, errOAuthAttemptUnavailable) {
			// Reloaded callbacks may follow a completed sign-in. Keep the existing
			// session; never exchange an unbound code or weaken the state check.
			if current, _ := server.sessions.Current(r); current != nil {
				destination := "/account"
				if current.CanWrite() {
					destination = "/studio"
				}
				http.Redirect(w, r, destination, http.StatusSeeOther)
				return
			}
			http.Redirect(w, r, "/auth/restart", http.StatusSeeOther)
			return
		}
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	// bitcoin++ supplies identity and a verified primary email. Insider owns
	// newsletter consent, so linking the local subscriber record never changes
	// a stream from never_selected/unsubscribed to subscribed.
	if user.Email != "" {
		if subscriber, subscriberErr := server.store.GetOrCreateSubscriber(r.Context(), user.Email, user.PersonID); subscriberErr != nil {
			server.logger.Printf("link bitcoin++ identity to Insider subscriber: %v", subscriberErr)
		} else {
			user.Subscriber = subscriber.Active(time.Now().UTC())
		}
	}
	destination := returnTo
	server.recordFunnelAuth(w, r, "signin_completed", returnTo)
	if destination == "" && user.CanWrite() {
		destination = "/studio"
	}
	if destination == "" {
		destination = "/"
	}
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

func (server *Server) restartLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	server.render(w, r, "auth_restart.tmpl", pageData{Title: "Sign in again · bitcoin++ Insider"})
}

func (server *Server) demoLogin(w http.ResponseWriter, r *http.Request) {
	if !server.config.DemoMode {
		http.NotFound(w, r)
		return
	}
	server.sessions.Create(w, &User{Author: Author{PersonID: "demo-editor", PublicID: "satoshi-nakamoto", Name: "Satoshi Nakamoto", PhotoURL: "", ProfileURL: server.config.BitcoinPlusPlus + "/whois/satoshi-nakamoto"}, Email: "editor@example.com", Roles: []string{"insider-editor"}, Membership: MemberActive})
	destination := safeReturnTo(r.URL.Query().Get("return_to"))
	if destination == "" {
		destination = "/studio"
	}
	http.Redirect(w, r, destination, http.StatusSeeOther)
}

func (server *Server) logout(w http.ResponseWriter, r *http.Request) {
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if err := server.sessions.Logout(w, r); err != nil {
		http.Error(w, "Sign-out could not be confirmed. Please try again.", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (server *Server) demoSubscribe(w http.ResponseWriter, r *http.Request) {
	if !server.config.DemoMode {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, "/?notice="+url.QueryEscape("Check your inbox to confirm your Insider subscription."), http.StatusSeeOther)
}

func (server *Server) newPublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	publication := &Publication{Kind: KindArticle, Status: StatusDraft, Access: AccessPublic, Series: SeriesArticles, Authors: []Author{user.Author}, Markdown: "## Start with the signal\n\nWrite the story in Markdown. The same source becomes the web article, email, and Nostr long-form post.", Destinations: []Destination{DestinationWeb, DestinationNostr, DestinationX}}
	if r.URL.Query().Get("kind") == "podcast" {
		publication.Kind = KindPodcast
		publication.Series = SeriesPodcasts
		publication.Podcast.Type = "full"
		publication.Destinations = []Destination{DestinationWeb}
		publication.EmailStreams = []string{SeriesPodcasts.NewsletterStream()}
		publication.Markdown = "## In this episode\n\nAdd show notes, guests, and useful links."
	}
	server.render(w, r, "editor.tmpl", pageData{Title: "New story", Publication: publication, User: user})
}

func (server *Server) resolveSchedule(w http.ResponseWriter, r *http.Request) {
	if server.requireWriter(w, r) == nil {
		return
	}
	value := strings.TrimSpace(r.URL.Query().Get("local"))
	instant, err := server.parseEditorialTime(value)
	if err != nil {
		// This endpoint resolves an editor's tentative form value. A nonexistent
		// daylight-saving time is an expected validation result, not a failed
		// application request, so return a structured 200 response and let the
		// form display the error without polluting the browser console.
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"valid": false,
			"error": "That local time does not exist in " + server.config.EditorialTimezone + ".",
		})
		return
	}
	local := instant.In(server.location)
	_, offsetSeconds := local.Zone()
	sign := "+"
	if offsetSeconds < 0 {
		sign = "-"
		offsetSeconds = -offsetSeconds
	}
	offset := sign + strconv.Itoa(offsetSeconds/3600)
	if minutes := (offsetSeconds % 3600) / 60; minutes != 0 {
		offset += ":" + strconv.Itoa(minutes)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"valid":    true,
		"timezone": server.config.EditorialTimezone,
		"local":    local.Format("Mon, Jan 2, 2006 at 3:04 PM MST"),
		"offset":   "UTC" + offset,
		"utc":      instant.Format(time.RFC3339),
	})
}

func (server *Server) createPublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	publication, err := server.publicationFromForm(r, nil, user)
	if err != nil {
		server.render(w, r, "editor.tmpl", pageData{Title: "New story", Publication: publication, User: user, FormError: err.Error()})
		return
	}
	if publication.Status == StatusScheduled && publication.DeliversTo(DestinationNostr) {
		publication.Status = StatusDraft
		server.render(w, r, "editor.tmpl", pageData{
			Title: "New story", Publication: publication, User: user,
			FormError:       "Save this draft first, then approve its exact Nostr event before scheduling.",
			NostrConfigured: server.nostrSigner != nil && server.nostrPublisher != nil,
		})
		return
	}
	if err := server.applyContributorAssignments(r, publication, user); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := server.store.SaveEditorial(r.Context(), publication, user, time.Time{}); err != nil {
		server.editorialSaveError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("Draft saved."), http.StatusSeeOther)
}

func (server *Server) editPublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if publication.Kind == KindDigest {
		server.renderDigest(w, r, publication, user)
		return
	}
	deliveries, _ := server.store.Deliveries(r.Context(), publication.ID)
	for _, delivery := range deliveries {
		if delivery.Destination == DestinationNostr {
			delivery.RelayReceipts = nostrRelayReceipts(delivery.Payload)
		}
	}
	server.refreshCampaignStats(r.Context(), publication.ID, deliveries)
	stats, _ := server.store.Stats(r.Context(), publication.ID)
	openAccessCampaign, campaignErr := server.store.OpenAccessCampaign(r.Context(), publication.ID)
	if campaignErr != nil && !errors.Is(campaignErr, ErrNotFound) {
		server.internalError(w, campaignErr)
		return
	}
	nostrSigning, _ := server.store.NostrSigning(r.Context(), publication.ID)
	nostrSigning = server.expireNostrSigning(r.Context(), nostrSigning)
	nostrSigningCurrent := nostrSigningMatches(publication, server.config.BaseURL, nostrSigning) == nil
	server.render(w, r, "editor.tmpl", pageData{Title: "Edit · " + publication.Title, Publication: publication, User: user, Notice: r.URL.Query().Get("notice"), Deliveries: deliveries, Stats: stats, OpenAccessCampaign: openAccessCampaign, NostrSigning: nostrSigning, NostrSigningCurrent: nostrSigningCurrent, NostrConfigured: server.nostrSigner != nil && server.nostrPublisher != nil})
}

func (server *Server) refreshCampaignStats(ctx context.Context, publicationID string, deliveries []*Delivery) {
	for _, delivery := range deliveries {
		if delivery.Destination != DestinationEmail || delivery.ExternalID == "" ||
			(delivery.Status != DeliveryAccepted && delivery.Status != DeliveryPublished && delivery.Status != DeliveryCanceled) {
			continue
		}
		stats, err := server.publisher.FetchCampaignStats(ctx, delivery)
		if err != nil {
			server.logger.Printf("refresh campaign %s stats: %v", delivery.ExternalID, err)
			return
		}
		current, _ := server.store.Stats(ctx, publicationID)
		if err := server.store.UpdateCampaignStats(ctx, publicationID, PublicationStats{
			Recipients: stats.RecipientCount, Scheduled: stats.ScheduledCount, Sent: stats.SentCount,
			Delivered: stats.DeliveredCount, Bounced: stats.BouncedCount, Complained: stats.ComplainedCount,
			UniqueOpens: current.UniqueOpens, TotalOpens: current.TotalOpens,
			CampaignStatus: stats.Status, CampaignLastError: stats.LastError,
		}); err != nil {
			server.logger.Printf("save campaign %s stats: %v", delivery.ExternalID, err)
		}
		return
	}
}

func (server *Server) updatePublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	existing, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !user.CanViewPublication(existing) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if !user.CanEditPublication(existing) {
		if r.FormValue("edit_mode") == "edit" || r.FormValue("action") == "schedule" || r.FormValue("contributors_present") != "" || !user.CanEditPendingRevision(existing) {
			http.Error(w, "Reviewers may suggest changes to their own proposal; the original author or an editor must approve them.", http.StatusForbidden)
			return
		}
	}
	if r.FormValue("edit_mode") == "suggest" || (!user.CanEditPublication(existing) && reviewableDraft(existing) && existing.Status != StatusScheduled) {
		if r.FormValue("action") == "schedule" {
			http.Error(w, "Switch to Editing before scheduling.", 409)
			return
		}
		cmd := reviewCommandFromForm(r)
		cmd.Action = "suggest"
		server.applyDraftReviewForm(w, r, user, cmd)
		return
	}
	if r.FormValue("action") == "schedule" && !user.CanSchedule(existing) {
		http.Error(w, "You may schedule only your own posts.", http.StatusForbidden)
		return
	}
	if r.FormValue("action") == "schedule" && existing.PendingRevision != nil {
		http.Error(w, "Approve pending changes before scheduling.", http.StatusConflict)
		return
	}
	expected := existing.UpdatedAt
	if value := r.FormValue("version"); value != "" {
		expected, err = time.Parse(time.RFC3339Nano, value)
		if err != nil || !expected.Equal(existing.UpdatedAt) {
			server.editorialSaveError(w, ErrEditorialConflict)
			return
		}
	}
	publication, err := server.publicationFromForm(r, publicationForEditing(existing), user)
	if err != nil {
		server.render(w, r, "editor.tmpl", pageData{Title: "Edit · " + existing.Title, Publication: publication, User: user, FormError: err.Error()})
		return
	}
	openAccessCampaign, campaignErr := server.store.OpenAccessCampaign(r.Context(), existing.ID)
	if campaignErr != nil && !errors.Is(campaignErr, ErrNotFound) {
		server.internalError(w, campaignErr)
		return
	}
	if openAccessCampaign != nil {
		invalidFundingAccess := openAccessCampaign.State == OpenAccessFunding && (publication.Access != AccessMembers || publication.PublicAt != nil)
		invalidUnlockedAccess := openAccessCampaign.State == OpenAccessUnlocked && publication.Access != AccessPublic
		if invalidFundingAccess || invalidUnlockedAccess {
			server.render(w, r, "editor.tmpl", pageData{
				Title: "Edit · " + existing.Title, Publication: publication, User: user,
				FormError: "Disable the open-access campaign before changing its access policy.", OpenAccessCampaign: openAccessCampaign,
			})
			return
		}
	}
	if publication.Status == StatusScheduled && !user.CanSchedule(existing) {
		http.Error(w, "Only the owning reporter or an editor can schedule publication.", http.StatusForbidden)
		return
	}
	if publication.Status == StatusScheduled && existing.Status != StatusScheduled && publication.DeliversTo(DestinationNostr) {
		signing, signingErr := server.store.NostrSigning(r.Context(), publication.ID)
		if signingErr != nil || nostrSigningMatches(publication, server.config.BaseURL, signing) != nil {
			server.render(w, r, "editor.tmpl", pageData{
				Title: "Edit · " + existing.Title, Publication: publication, User: user,
				FormError:          "Save the final draft, approve its exact Nostr event, then schedule it. Content, access, URL, or timing changes require a new signature.",
				OpenAccessCampaign: openAccessCampaign, NostrSigning: signing, NostrConfigured: server.nostrSigner != nil && server.nostrPublisher != nil,
			})
			return
		}
	}
	if err := server.applyContributorAssignments(r, publication, user); err != nil {
		if errors.Is(err, ErrEditorialForbidden) {
			server.editorialSaveError(w, err)
		} else {
			http.Error(w, err.Error(), http.StatusBadRequest)
		}
		return
	}
	message := "Changes saved."
	if existing.PendingRevision != nil || ((!user.CanSchedule(existing) || r.FormValue("action") == "review") && (existing.Status == StatusPublished || existing.Status == StatusScheduled)) {
		revision := clonePublication(publication)
		revision.PendingRevision, revision.RevisionAuthor = nil, ""
		revision.Status = StatusDraft
		if r.FormValue("action") == "review" {
			revision.Status = StatusReview
		}
		publication = clonePublication(existing)
		publication.Contributors = revision.Contributors
		publication.PendingRevision, publication.RevisionAuthor = revision, user.Name
		publication.RevisionAuthorID = user.PersonID
		message = "Changes saved for review. The current publication is unchanged."
	}
	if err := server.store.SaveEditorial(r.Context(), publication, user, expected); err != nil {
		server.editorialSaveError(w, err)
		return
	}
	server.wakeXArticleStaging()
	http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape(message), http.StatusSeeOther)
}

func (server *Server) publishPublication(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !user.CanSchedule(publication) {
		http.Error(w, "Only the post's reporter or an editor may publish it.", http.StatusForbidden)
		return
	}
	if publication.PendingRevision != nil {
		http.Error(w, "Review pending changes before publishing.", http.StatusConflict)
		return
	}
	if err := publication.ValidatePublicationPolicy(); err != nil {
		http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	if publication.DeliversTo(DestinationNostr) {
		signing, signingErr := server.store.NostrSigning(r.Context(), publication.ID)
		if signingErr != nil || nostrSigningMatches(publication, server.config.BaseURL, signing) != nil {
			http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("Approve the exact Nostr event before publishing, or remove Nostr from this publication."), http.StatusSeeOther)
			return
		}
		publishedAt := time.Unix(signing.SignedEvent.CreatedAt, 0).UTC()
		for _, tag := range signing.SignedEvent.Tags {
			if len(tag) == 2 && tag[0] == "published_at" {
				if unix, parseErr := strconv.ParseInt(tag[1], 10, 64); parseErr == nil {
					publishedAt = time.Unix(unix, 0).UTC()
				}
				break
			}
		}
		publication.PublishedAt = &publishedAt
	}
	if err := server.store.PublishNow(r.Context(), publication); err != nil {
		if errors.Is(err, ErrEditorialConflict) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		server.internalError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("Published. Syndication destinations have been queued."), http.StatusSeeOther)
}

func (server *Server) cancelDelivery(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	destination := Destination(r.PathValue("destination"))
	if !destination.Valid() || destination == DestinationWeb || destination == DestinationPodcast {
		http.Error(w, "This destination cannot be canceled.", http.StatusBadRequest)
		return
	}
	publicationID := r.PathValue("id")
	publication, err := server.store.GetByID(r.Context(), publicationID)
	if err != nil || !user.CanSchedule(publication) {
		http.Error(w, "Only the post's reporter or an editor may cancel delivery.", http.StatusForbidden)
		return
	}
	if err := server.store.CancelDelivery(r.Context(), publicationID, destination); err != nil {
		if errors.Is(err, ErrNotFound) {
			http.Error(w, "The delivery is already complete or cannot be canceled.", http.StatusConflict)
			return
		}
		server.internalError(w, err)
		return
	}
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}
	http.Redirect(w, r, "/studio/articles/"+publicationID+"/edit?notice="+url.QueryEscape("Cancellation requested. Messages already delivered cannot be recalled."), http.StatusSeeOther)
}

func (server *Server) previewEmail(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	publication = publicationForEditing(publication)
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	recommendations, _ := Recommend(r.Context(), server.store, publication, 3)
	token := OpenTrackingToken(server.config.TrackingSecret, publication.ID, user.PersonID)
	markup, err := RenderEmail(publication, recommendations, server.config.BaseURL, token, server.config.BitcoinPlusPlus+"/dashboard/insider")
	if err != nil {
		server.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src https: http: data:; style-src 'unsafe-inline'")
	_, _ = w.Write([]byte(markup))
}

func (server *Server) prepareAssetUpload(w http.ResponseWriter, r *http.Request) {
	if server.requireEditingContext(w, r) == nil {
		return
	}
	if !server.validCSRF(r) {
		writeJSONError(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if server.assets == nil {
		writeJSONError(w, "asset storage is not configured", http.StatusServiceUnavailable)
		return
	}
	var request AssetRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeJSONError(w, "invalid upload request", http.StatusBadRequest)
		return
	}
	request, err := validateAssetRequest(request, server.maxAssetBytes)
	if err != nil {
		writeJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	asset, err := server.assets.Prepare(r.Context(), request)
	if err != nil {
		server.logger.Printf("prepare asset upload: %v", err)
		writeJSONError(w, "could not prepare the upload", http.StatusServiceUnavailable)
		return
	}
	asset.Markdown = assetMarkdown(asset, request.Alt)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(asset)
}

func (server *Server) putLocalAsset(w http.ResponseWriter, r *http.Request) {
	if server.requireEditingContext(w, r) == nil {
		return
	}
	if !server.validCSRF(r) {
		writeJSONError(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	local, ok := server.assets.(*LocalAssetStorage)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.ContentLength < 0 || r.ContentLength > server.maxAssetBytes {
		writeJSONError(w, "invalid upload size", http.StatusBadRequest)
		return
	}
	body := http.MaxBytesReader(w, r.Body, server.maxAssetBytes+1)
	if err := local.Put(r.Context(), r.PathValue("key"), r.Header.Get("Content-Type"), r.ContentLength, body); err != nil {
		writeJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (server *Server) publicationFromForm(r *http.Request, existing *Publication, user *User) (*Publication, error) {
	publication, err := server.publicationFieldsFromForm(r, existing, user)
	if err != nil {
		return publication, err
	}
	if publication.Access == AccessPublic && publication.PublicAt != nil {
		return publication, errors.New("open publications do not need a later public release time")
	}
	if publication.Status == StatusScheduled && (publication.PublishAt == nil || !publication.PublishAt.After(time.Now())) {
		return publication, errors.New("scheduled stories need a future publication time")
	}
	if publication.Status == StatusScheduled {
		if err := publication.ValidatePublicationPolicy(); err != nil {
			return publication, err
		}
	}
	if publication.EmailSendAt != nil && !publication.DeliversTo(DestinationEmail) {
		return publication, errors.New("an email delivery time requires the Email destination")
	}
	if publication.Status == StatusScheduled && publication.EmailSendAt != nil && publication.PublishAt != nil && publication.EmailSendAt.Before(*publication.PublishAt) {
		return publication, errors.New("email delivery cannot be scheduled before web publication")
	}
	return publication, publication.Validate()
}

// Read the editor's fields separately from publication validation so an unfinished
// draft can be exported without requiring it to be ready to save or schedule.
func (server *Server) publicationFieldsFromForm(r *http.Request, existing *Publication, user *User) (*Publication, error) {
	if err := r.ParseForm(); err != nil {
		return existing, errors.New("invalid form")
	}
	publication := clonePublication(existing)
	wasPublished := existing != nil && existing.Status == StatusPublished
	if publication == nil {
		publication = &Publication{Authors: []Author{user.Author}, Series: SeriesArticles}
	}
	publication.Title = strings.TrimSpace(r.FormValue("title"))
	publication.Slug = slugify(r.FormValue("slug"))
	publication.Dek = strings.TrimSpace(r.FormValue("dek"))
	publication.Markdown = strings.TrimSpace(r.FormValue("markdown"))
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	publication.CoverURL = strings.TrimSpace(r.FormValue("cover_url"))
	publication.CoverAlt = strings.TrimSpace(r.FormValue("cover_alt"))
	if r.Form.Has("x_cover_position") {
		publication.XCoverPosition = strings.TrimSpace(r.FormValue("x_cover_position"))
	}
	publication.Kind = ContentKind(r.FormValue("kind"))
	publication.Access = AccessLevel(r.FormValue("access"))
	if series := PublicationSeries(r.FormValue("series")); series != "" {
		publication.Series = series
	}
	if publication.Series == "" {
		publication.Series = SeriesArticles
	}
	publication.AccessReason = strings.TrimSpace(r.FormValue("access_reason"))
	publication.Tags = splitTags(r.FormValue("tags"))
	if !wasPublished {
		if r.Form.Has("x_format") {
			publication.XFormat = strings.TrimSpace(r.FormValue("x_format"))
		}
		publication.Destinations = []Destination{DestinationWeb}
		seenDestinations := map[Destination]bool{DestinationWeb: true}
		for _, value := range r.Form["destinations"] {
			destination := Destination(strings.TrimSpace(value))
			if destination == "" || seenDestinations[destination] {
				continue
			}
			seenDestinations[destination] = true
			publication.Destinations = append(publication.Destinations, destination)
		}
		publication.EmailStreams = append([]string(nil), r.Form["email_streams"]...)
		publication.EmailSubject = strings.TrimSpace(r.FormValue("email_subject"))
		publication.EmailPreview = strings.TrimSpace(r.FormValue("email_preview"))
	}
	if publication.Slug == "" {
		publication.Slug = slugify(publication.Title)
	}
	action := r.FormValue("action")
	switch action {
	case "review":
		publication.Status = StatusReview
	case "schedule":
		publication.Status = StatusScheduled
	case "unschedule":
		if publication.Status != StatusScheduled {
			return publication, errors.New("only scheduled stories can be returned to draft")
		}
		publication.Status = StatusDraft
	default:
		if publication.Status != StatusPublished && publication.Status != StatusScheduled {
			publication.Status = StatusDraft
		}
	}
	if !wasPublished && user.CanSchedule(publication) && r.Form.Has("publish_at") {
		previous := publication.PublishAt
		publication.PublishAt = nil
		if value := strings.TrimSpace(r.FormValue("publish_at")); value != "" {
			parsed, err := server.calendarFormTime(value, previous)
			if err != nil {
				return publication, errors.New("publication time is invalid")
			}
			publication.PublishAt = parsed
		}
	}
	if user.CanSchedule(publication) && r.Form.Has("public_at") {
		previous := publication.PublicAt
		publication.PublicAt = nil
		if value := strings.TrimSpace(r.FormValue("public_at")); value != "" {
			parsed, err := server.calendarFormTime(value, previous)
			if err != nil {
				return publication, errors.New("public release time is invalid")
			}
			publication.PublicAt = parsed
		}
	}
	publication.PermanentPaywallAcknowledged = r.FormValue("permanent_paywall_acknowledged") != ""
	if !wasPublished && user.CanSchedule(publication) && r.Form.Has("email_send_at") {
		previous := publication.EmailSendAt
		publication.EmailSendAt = nil
		if value := strings.TrimSpace(r.FormValue("email_send_at")); value != "" {
			parsed, err := server.calendarFormTime(value, previous)
			if err != nil {
				return publication, errors.New("email delivery time is invalid")
			}
			publication.EmailSendAt = parsed
		}
	}
	if publication.Kind == KindPodcast || publication.Kind == KindVideo {
		var bytes int64
		if value := strings.TrimSpace(r.FormValue("media_bytes")); value != "" {
			var err error
			bytes, err = strconv.ParseInt(value, 10, 64)
			if err != nil || bytes < 0 {
				return publication, errors.New("file size must be a nonnegative number of bytes")
			}
		}
		var duration time.Duration
		if value := strings.TrimSpace(r.FormValue("media_duration")); value != "" {
			var err error
			duration, err = time.ParseDuration(value)
			if err != nil || duration < 0 {
				return publication, errors.New("use a duration such as 48m12s")
			}
		}
		mediaURL := strings.TrimSpace(r.FormValue("media_url"))
		mediaType := strings.TrimSpace(r.FormValue("media_type"))
		if mediaURL != "" || bytes != 0 || duration != 0 {
			publication.Media = &Media{URL: mediaURL, MIMEType: mediaType, Bytes: bytes, Duration: duration}
		} else {
			publication.Media = nil
		}
	} else {
		publication.Media = nil
	}
	if publication.Kind == KindPodcast && r.Form.Has("podcast_fields") {
		publication.Podcast.Type = strings.TrimSpace(r.FormValue("podcast_type"))
		publication.Podcast.Explicit = r.FormValue("podcast_explicit") == "1"
		for _, field := range []struct {
			name   string
			target *int
		}{{"podcast_episode", &publication.Podcast.Episode}, {"podcast_season", &publication.Podcast.Season}} {
			value := strings.TrimSpace(r.FormValue(field.name))
			*field.target = 0
			if value != "" {
				n, err := strconv.Atoi(value)
				if err != nil || n < 0 {
					return publication, errors.New("episode and season numbers must be positive whole numbers")
				}
				*field.target = n
			}
		}
	}
	if publication.Kind != KindPodcast {
		publication.Podcast = PodcastEpisode{}
		publication.PodcastGUID = ""
	}
	return publication, nil
}

func (server *Server) parseEditorialTime(value string) (time.Time, error) {
	parsed, err := time.ParseInLocation("2006-01-02T15:04", value, server.location)
	if err != nil {
		return time.Time{}, err
	}
	if parsed.In(server.location).Format("2006-01-02T15:04") != value {
		return time.Time{}, errors.New("local time does not exist in the editorial timezone")
	}
	return parsed.UTC(), nil
}

func (server *Server) render(w http.ResponseWriter, r *http.Request, name string, data pageData) {
	w.Header().Set("Cache-Control", "private, no-store")
	closure, err := server.store.ServiceClosure(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	if closure != nil {
		data.ServiceClosesAt = closure.ClosesAt
	}
	data.ServiceClosed = closureEffective(closure, time.Now())
	user, csrf := server.sessions.Current(r)
	if data.User == nil {
		data.User = user
	}
	if name == "editor.tmpl" && data.Publication != nil {
		if data.Publication.ID != "" {
			if review, err := server.store.DraftReview(r.Context(), data.Publication.ID, data.User); err == nil {
				data.DraftReviewPage = draftReviewView(data.Publication, data.User, review)
				data.OpenSuggestions = data.DraftReviewPage.OpenSuggestions
				data.EditorReview = editorReviewView(data.Publication, data.User, review)
			}
		}
		data.SuggestionOnly = !data.User.CanEditPublication(data.Publication) && reviewableDraft(data.Publication)
		data.ReviewLocked = !data.User.CanEditPendingRevision(data.Publication)
		data.HasPendingRevision = data.Publication.PendingRevision != nil
		data.CanonicalStatus = data.Publication.Status
		if canStageXArticle(data.Publication) {
			data.XArticlePreview = server.xArticlePreview(r.Context(), data.Publication)
		}
		if data.HasPendingRevision {
			data.Publication = publicationForEditing(data.Publication)
		}
		// Validation errors render the editor directly, so signing status must not
		// depend on which handler supplied the page data. Check the submitted copy.
		data.NostrConfigured = server.nostrSigner != nil && server.nostrPublisher != nil
		if data.NostrSigning == nil && data.Publication.ID != "" {
			data.NostrSigning, _ = server.store.NostrSigning(r.Context(), data.Publication.ID)
		}
		data.NostrSigning = server.expireNostrSigning(r.Context(), data.NostrSigning)
		data.NostrSigningCurrent = nostrSigningMatches(data.Publication, server.config.BaseURL, data.NostrSigning) == nil
		if data.NostrSigning != nil && (data.NostrSigning.State == NostrSigningRequesting || data.NostrSigning.State == NostrSigningAwaitingApproval) {
			expected := publicationNostrEvent(data.Publication, server.config.BaseURL, time.Unix(data.NostrSigning.UnsignedEvent.CreatedAt, 0))
			data.NostrSigningActive = data.NostrSigning.SourceDigest == nostrSourceDigest(expected)
		}
		if data.User.CanAssignContributors(data.Publication) {
			people, err := server.contributorDirectory(r.Context())
			if err != nil {
				data.ContributorError = "Contributor directory is unavailable. Existing assignments are preserved."
			} else {
				seen := map[string]bool{}
				data.ContributorOptions = people
				for _, person := range people {
					seen[person.PersonID] = true
				}
				for _, person := range data.Publication.Contributors {
					if !seen[person.PersonID] {
						data.ContributorOptions = append(data.ContributorOptions, person)
					}
				}
			}
		}
	}
	data.CSRF, data.Year, data.DemoMode = csrf, time.Now().Year(), server.config.DemoMode
	switch name {
	case "studio.tmpl", "editor.tmpl", "draft_review.tmpl", "draft_delete.tmpl":
		data.StudioSection = "Publications"
	case "calendar.tmpl":
		data.StudioSection = "Calendar"
	case "board.tmpl", "story.tmpl":
		data.StudioSection = "Story board"
	case "publication_templates.tmpl":
		data.StudioSection = "Templates"
	case "digests.tmpl", "digest.tmpl":
		data.StudioSection = "Weekly digests"
	case "access_grants.tmpl":
		data.StudioSection = "Access grants"
	case "podcast_settings.tmpl":
		data.StudioSection = "Podcasts"
	case "youtube.tmpl":
		data.StudioSection = "YouTube channel"
	case "earnings.tmpl":
		data.StudioSection = "Earnings"
	case "tip_shares.tmpl":
		data.StudioSection = "Tip settings"
	case "funnel.tmpl":
		data.StudioSection = "Reader conversion"
	case "reach.tmpl":
		data.StudioSection = "Reach"
	}
	if data.BodyClass == "" {
		switch name {
		case "article.tmpl":
			data.BodyClass = "article-page"
		case "search.tmpl":
			data.BodyClass = "search-page-body"
		}
		if data.StudioSection != "" {
			data.BodyClass = "studio-page"
		}
	}
	data.EditorialTimezone = server.config.EditorialTimezone
	data.BitcoinPlusPlusURL = strings.TrimRight(server.config.BitcoinPlusPlus, "/")
	if data.CanonicalURL == "" {
		data.CanonicalURL = strings.TrimRight(server.config.BaseURL, "/") + r.URL.Path
	}
	data.SubscribeURL = "/subscribe"
	data.SubscribeStream = SeriesLastWeekInBitcoin.NewsletterStream()
	if data.Publication != nil {
		if stream := data.Publication.Series.NewsletterStream(); stream != "" {
			data.SubscribeStream = stream
		}
	}
	if stream, ok := newsletterStream(data.SubscribeStream); ok {
		data.SubscribeLabel = stream.Name
	}
	data.MembershipURL = "/checkout"
	data.SignInURL = "/auth/login"
	if data.Publication != nil {
		data.MembershipURL += "?return_to=" + url.QueryEscape("/p/"+data.Publication.Slug)
		if name == "article.tmpl" {
			data.SignInURL += "?return_to=" + url.QueryEscape("/p/"+data.Publication.Slug)
		}
	} else if name == "checkout.tmpl" {
		data.SignInURL += "?return_to=" + url.QueryEscape(r.URL.RequestURI())
	}
	data.AssetUploads = server.assets != nil
	data.AssetUploadLimit = humanBytes(server.maxAssetBytes)
	data.HasXEmbeds = name == "article.tmpl" && !data.ArticlePreview && data.Publication != nil && data.Publication.HTML != "" && strings.Contains(data.Publication.HTML, `class="twitter-tweet`)
	data.TipsEnabled = !data.ServiceClosed && server.tipsEnabled()
	data.TipTotalsEnabled = server.tipsEnabled()
	if data.Publication != nil && !data.Publication.hasLinkedAuthors() {
		data.TipsEnabled = false
	}
	data.OpenAccessCheckout = !data.ServiceClosed && !server.config.LegacyCheckoutDisabled && (server.config.DemoMode || (strings.TrimSpace(server.config.CommerceCheckoutEndpoint) != "" && strings.TrimSpace(server.config.CommerceToken) != ""))
	data.GiftSharingEnabled = !data.ServiceClosed && len(server.config.TrackingSecret) > 0
	data.CheckoutRequestID = randomID()
	data.CheckoutExpiresAt = time.Now().UTC().Add(commerceQuoteTTL).Format(time.RFC3339)
	if !data.ServiceClosed && name == "article.tmpl" && data.Publication != nil && data.ArticleAccess != AccessPublic {
		data.FunnelKind = "article"
		if data.ArticlePreview {
			data.FunnelKind = "paywall"
		}
		data.FunnelToken = server.funnelPageToken(w, r, data.FunnelKind, data.Publication.ID)
	} else if !data.ServiceClosed && name == "checkout.tmpl" && data.ReaderCheckout != nil && !data.ReaderCheckout.Waiting {
		data.FunnelKind = "checkout"
		data.FunnelToken = server.funnelPageToken(w, r, data.FunnelKind, server.funnelArticle(r, r.URL.RequestURI()))
	}
	profileContext, cancelProfiles := context.WithTimeout(r.Context(), authorProfileTimeout)
	if name == "article.tmpl" {
		data.ReachToken, data.ReachKind = server.reachPageToken(r, data)
	}
	defer cancelProfiles()
	funcs := template.FuncMap{
		"quietEditorNotice":  quietEditorNotice,
		"xReachProblem":      xReachProblem,
		"authorURL":          authorArchiveURL,
		"sectionURL":         sectionArchiveURL,
		"displayAuthor":      func(author Author) Author { return server.displayAuthor(profileContext, author) },
		"displayContributor": func(credit PublicAccessCredit) Author { return server.displayContributor(profileContext, credit) },
		"reviewThreadContext": func(thread draftThreadView) any {
			return struct {
				Thread draftThreadView
				Page   pageData
			}{thread, data}
		},
		"reviewProposalContext": func(proposal editorReviewProposal) any {
			return struct {
				Proposal editorReviewProposal
				Page     pageData
			}{proposal, data}
		},
		"storyDeadline": storyDeadline,
		"storySchedule": func(at *time.Time) string {
			if at == nil {
				return ""
			}
			return at.In(server.location).Format("Jan 2 · 3:04 PM MST")
		},
		"safeHTML": func(value string) template.HTML { return template.HTML(value) },
		"date": func(value *time.Time) string {
			if value == nil {
				return ""
			}
			return value.Format("Jan 2, 2006")
		},
		"dateValue":     func(value time.Time) string { return value.Format("Jan 2, 2006") },
		"datetimeValue": func(value time.Time) string { return value.Format("Jan 2, 2006 15:04 MST") },
		"datetimeLocal": func(value *time.Time) string {
			if value == nil {
				return ""
			}
			return value.In(server.location).Format("2006-01-02T15:04")
		},
		"hasDestination": func(publication *Publication, value string) bool {
			return publication != nil && publication.DeliversTo(Destination(value))
		},
		"hasStream": func(publication *Publication, value string) bool {
			if publication == nil {
				return false
			}
			for _, stream := range publication.EmailStreams {
				if stream == value {
					return true
				}
			}
			return false
		},
		"readingTime": readingTime, "join": strings.Join, "initials": initials, "protocolID": protocolID,
		"mediaDuration": func(media *Media) string {
			if media == nil || media.Duration <= 0 {
				return ""
			}
			return strings.TrimPrefix(formatDuration(media.Duration), "00:")
		},
		"formatUSD":        FormatUSD,
		"editorialVersion": func(value time.Time) string { return value.Format(time.RFC3339Nano) },
		"assignedContributor": func(publication *Publication, id string) bool {
			for _, person := range publication.Contributors {
				if person.PersonID == id {
					return true
				}
			}
			return false
		},
		"receiptSubtotal": func(receipt *Receipt) string {
			if receipt == nil {
				return FormatUSD(0)
			}
			return FormatUSD(receipt.AmountCents - receipt.TaxCents)
		},
		"usdInput": func(cents int64) string { return strconv.FormatFloat(float64(cents)/100, 'f', 2, 64) },
		"seriesLabel": func(publication *Publication) string {
			if publication == nil {
				return "Insider"
			}
			return publication.Series.Label()
		},
		"accessLabel": func(publication *Publication) string {
			if publication == nil {
				return ""
			}
			return publication.AccessLabel(time.Now().UTC())
		},
		"accessClass": func(publication *Publication) string {
			if publication == nil {
				return "members"
			}
			return string(publication.EffectiveAccess(time.Now().UTC()))
		},
		"accessShort": func(publication *Publication) string {
			if publication == nil {
				return "Membership required"
			}
			switch publication.EffectiveAccess(time.Now().UTC()) {
			case AccessPublic:
				return "Full story · no account"
			case AccessSubscribers:
				return "Free email signup"
			default:
				return "Membership or single-story unlock"
			}
		},
	}
	tmpl, err := template.New("base.tmpl").Funcs(funcs).ParseFS(webFiles, "web/templates/base.tmpl", "web/templates/review_comments.tmpl", "web/templates/editor_review.tmpl", "web/templates/"+name)
	if err != nil {
		server.internalError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, "base", data); err != nil {
		server.logger.Printf("render %s: %v", name, err)
	}
}

func (server *Server) requireWriter(w http.ResponseWriter, r *http.Request) *User {
	user, _ := server.sessions.Current(r)
	if user == nil {
		destination := "/auth/login"
		if r.Method == http.MethodGet {
			if returnTo := safeReturnTo(r.URL.RequestURI()); returnTo != "" {
				destination += "?return_to=" + url.QueryEscape(returnTo)
			}
		}
		http.Redirect(w, r, destination, http.StatusSeeOther)
		return nil
	}
	if !user.CanWrite() {
		http.Error(w, "Insider editorial access required.", http.StatusForbidden)
		return nil
	}
	return user
}
func (server *Server) requireEditor(w http.ResponseWriter, r *http.Request) *User {
	user := server.requireWriter(w, r)
	if user != nil && !user.CanEdit() {
		http.Error(w, "Insider editor access required.", http.StatusForbidden)
		return nil
	}
	return user
}
func (server *Server) validCSRF(r *http.Request) bool {
	_, expected := server.sessions.Current(r)
	provided := r.Header.Get("X-CSRF-Token")
	if provided == "" {
		provided = r.FormValue("csrf")
	}
	return expected != "" && len(expected) == len(provided) && subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}
func (server *Server) internalError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrServiceClosed) {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}
	server.logger.Printf("request failed: %v", err)
	http.Error(w, "Something went wrong.", http.StatusInternalServerError)
}
func (server *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' https:; img-src 'self' https: data:; style-src 'self'; script-src 'self' https://platform.twitter.com; frame-src 'self' https://platform.twitter.com https://syndication.twitter.com https://www.youtube-nocookie.com https://www.youtube.com; media-src 'self' https: blob:; frame-ancestors 'none'; base-uri 'self'; form-action 'self' https://btcpp.dev https://accounts.google.com https://x.com https://checkout.stripe.com https://checkout.opennode.com https://checkout.dev.opennode.com")
		next.ServeHTTP(w, r)
	})
}

func cacheAssets(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		next.ServeHTTP(w, r)
	})
}

func writeJSONError(w http.ResponseWriter, message string, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func slugify(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var output strings.Builder
	dash := false
	for _, r := range value {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			output.WriteRune(r)
			dash = false
		} else if output.Len() > 0 && !dash {
			output.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(output.String(), "-")
}
func splitTags(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' })
	tags := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		field = strings.ToLower(strings.TrimSpace(field))
		if field != "" && !seen[field] {
			seen[field] = true
			tags = append(tags, field)
		}
	}
	return tags
}
func readingTime(publication *Publication) int {
	words := len(strings.Fields(PlainText(publication.Markdown)))
	minutes := (words + 219) / 220
	if minutes < 1 {
		return 1
	}
	return minutes
}
func protocolID(value string) string {
	digest := sha256.Sum256([]byte(value))
	return strings.ToUpper(hex.EncodeToString(digest[:4]))
}

func previewBoundary(markdown string) string {
	if HasEditorPreviewBreak(markdown) {
		return "editor cut"
	}
	return strconv.Itoa(MemberPreviewPercent) + "%"
}
func initials(name string) string {
	fields := strings.Fields(name)
	var letters string
	for _, field := range fields {
		if runes := []rune(field); len(runes) > 0 {
			letters += strings.ToUpper(string(runes[0]))
		}
	}
	runes := []rune(letters)
	if len(runes) > 2 {
		return string(runes[:2])
	}
	return letters
}
