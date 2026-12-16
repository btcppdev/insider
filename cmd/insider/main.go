package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/btcppdev/insider/internal/emaildirectory"
	"github.com/btcppdev/insider/internal/insider"
)

func main() {
	logger := log.New(os.Stdout, "insider: ", log.LstdFlags|log.LUTC)
	baseURL := env("BASE_URL", "http://localhost:8890")
	btcppURL := env("BTCPP_BASE_URL", "https://btcpp.dev")
	demoMode := strings.EqualFold(env("DEMO_MODE", "true"), "true")
	sessionSecret := env("SESSION_SECRET", "development-only-secret-change-me")
	assetStorage := configureAssetStorage(demoMode, baseURL, logger)
	if !demoMode {
		if sessionSecret == "development-only-secret-change-me" || len(sessionSecret) < 32 || os.Getenv("BTCPP_OAUTH_CLIENT_ID") == "" || os.Getenv("INSIDER_DATABASE_URL") == "" || assetStorage == nil {
			logger.Fatal("production requires SESSION_SECRET, BTCPP_OAUTH_CLIENT_ID, INSIDER_DATABASE_URL, and SPACES_* asset storage")
		}
	}
	config := insider.ServerConfig{
		X:                          insider.XConfig{ClientID: os.Getenv("INSIDER_X_CLIENT_ID"), ClientSecret: os.Getenv("INSIDER_X_CLIENT_SECRET"), Username: env("INSIDER_X_USERNAME", "btcinsider__"), TokenKey: os.Getenv("INSIDER_X_TOKEN_KEY")},
		YouTube:                    insider.YouTubeConfig{ClientID: os.Getenv("INSIDER_YOUTUBE_CLIENT_ID"), ClientSecret: os.Getenv("INSIDER_YOUTUBE_CLIENT_SECRET"), ChannelID: os.Getenv("INSIDER_YOUTUBE_CHANNEL_ID"), TokenKey: os.Getenv("INSIDER_YOUTUBE_TOKEN_KEY")},
		XUserAccessToken:           os.Getenv("X_USER_ACCESS_TOKEN"),
		CommerceManagementEndpoint: os.Getenv("BTCPP_COMMERCE_MANAGEMENT_ENDPOINT"),
		RecurringMembershipEnabled: strings.EqualFold(os.Getenv("INSIDER_RECURRING_MEMBERSHIP_ENABLED"), "true"),
		LegacyCheckoutDisabled:     strings.EqualFold(os.Getenv("INSIDER_LEGACY_CHECKOUT_DISABLED"), "true"),
		EmailDirectoryToken:        os.Getenv("EMAIL_DIRECTORY_TOKEN"),
		BaseURL:                    baseURL, BitcoinPlusPlus: btcppURL, TrackingSecret: []byte(sessionSecret),
		DemoMode: demoMode, PodcastArtwork: strings.TrimRight(baseURL, "/") + "/podcast/artwork.jpg",
		PublishWebhook: os.Getenv("PUBLISH_WEBHOOK_URL"), PublishToken: os.Getenv("PUBLISH_WEBHOOK_TOKEN"),
		EditorialTimezone: env("EDITORIAL_TIMEZONE", "America/Chicago"),
		TipEndpoint:       os.Getenv("BTCPP_TIP_ENDPOINT"), TipToken: os.Getenv("BTCPP_TIP_TOKEN"),
		ArticlePurchaseURL:       os.Getenv("BTCPP_ARTICLE_PURCHASE_URL"),
		CommerceCheckoutEndpoint: os.Getenv("BTCPP_COMMERCE_CHECKOUT_ENDPOINT"),
		CommerceToken:            os.Getenv("BTCPP_COMMERCE_TOKEN"),
		CommerceFulfillmentToken: os.Getenv("INSIDER_COMMERCE_FULFILLMENT_TOKEN"),
		AccountEventsToken:       os.Getenv("INSIDER_ACCOUNT_EVENTS_TOKEN"),
		MailerEndpoint:           os.Getenv("MAILER_ENDPOINT"),
		MailerSecret:             os.Getenv("MAILER_SECRET"),
		MailerFrom:               os.Getenv("MAILER_FROM"),
		MailerDomain:             os.Getenv("MAILER_DOMAIN"),
		ProjectionEndpoint:       os.Getenv("BTCPP_PROJECTION_ENDPOINT"),
		ProjectionToken:          os.Getenv("BTCPP_PROJECTION_TOKEN"),
		AssetStorage:             assetStorage,
		OAuth:                    insider.OAuthConfig{BaseURL: btcppURL, ClientID: os.Getenv("BTCPP_OAUTH_CLIENT_ID"), ClientSecret: os.Getenv("BTCPP_OAUTH_CLIENT_SECRET"), RedirectURL: strings.TrimRight(baseURL, "/") + "/auth/callback", TokenKey: sessionSecret},
	}
	if err := config.YouTube.Validate(); err != nil {
		logger.Fatal(err)
	}
	if err := config.X.Validate(); err != nil {
		logger.Fatal(err)
	}
	if !demoMode || config.EmailDirectoryToken != "" {
		if err := (&emaildirectory.Client{BaseURL: btcppURL, Token: config.EmailDirectoryToken, Service: "insider"}).Validate(); err != nil {
			logger.Fatal("EMAIL_DIRECTORY_TOKEN and a valid BTCPP_BASE_URL are required")
		}
	}
	if config.AccountEventsToken != "" && len(strings.TrimSpace(config.AccountEventsToken)) < 32 {
		logger.Fatal("INSIDER_ACCOUNT_EVENTS_TOKEN must contain at least 32 characters")
	}
	if config.MailerEndpoint != "" || config.MailerSecret != "" || config.MailerFrom != "" || config.MailerDomain != "" {
		if err := (insider.DirectMailer{Endpoint: config.MailerEndpoint, Secret: config.MailerSecret, From: config.MailerFrom, Domain: config.MailerDomain}).Validate(); err != nil {
			logger.Fatalf("direct mailer configuration: %v", err)
		}
	}
	nostrValues := []string{os.Getenv("NOSTR_BUNKER_URI"), os.Getenv("NOSTR_CLIENT_SECRET"), os.Getenv("NOSTR_PUBLISHER_PUBKEY"), os.Getenv("NOSTR_RELAYS")}
	nostrConfigured := 0
	for _, value := range nostrValues {
		if strings.TrimSpace(value) != "" {
			nostrConfigured++
		}
	}
	if nostrConfigured != 0 && nostrConfigured != len(nostrValues) {
		logger.Fatal("NOSTR_BUNKER_URI, NOSTR_CLIENT_SECRET, NOSTR_PUBLISHER_PUBKEY, and NOSTR_RELAYS must be configured together")
	}
	if nostrConfigured == len(nostrValues) {
		signer, err := insider.NewBunkerNostrSigner(nostrValues[0], nostrValues[1], nostrValues[2], baseURL)
		if err != nil {
			logger.Fatal(err)
		}
		publisher, err := insider.NewRelayNostrPublisher(splitCommaSeparated(nostrValues[3]), demoMode)
		if err != nil {
			logger.Fatal(err)
		}
		config.NostrSigner, config.NostrPublisher = signer, publisher
	}
	var store insider.Store = insider.NewMemoryStore(seedContent()...)
	if databaseURL := os.Getenv("INSIDER_DATABASE_URL"); databaseURL != "" {
		postgres, err := insider.OpenPostgres(context.Background(), databaseURL)
		if err != nil {
			logger.Fatal(err)
		}
		defer postgres.Close()
		if err := postgres.Migrate(context.Background()); err != nil {
			logger.Fatal(err)
		}
		store = postgres
	}
	server := insider.NewServer(config, store, logger)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go server.StartScheduler(ctx)
	httpServer := &http.Server{Addr: env("ADDR", ":8890"), Handler: server.Routes(), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdown)
	}()
	logger.Printf("listening on %s", httpServer.Addr)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Fatal(err)
	}
}

func splitCommaSeparated(value string) []string {
	parts := strings.Split(value, ",")
	clean := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			clean = append(clean, part)
		}
	}
	return clean
}

func env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func configureAssetStorage(demoMode bool, baseURL string, logger *log.Logger) insider.AssetStorage {
	spaces := insider.SpacesAssetConfig{
		Endpoint:  os.Getenv("SPACES_ENDPOINT"),
		Region:    os.Getenv("SPACES_REGION"),
		Bucket:    os.Getenv("SPACES_BUCKET"),
		Key:       os.Getenv("SPACES_KEY"),
		Secret:    os.Getenv("SPACES_SECRET"),
		PublicURL: os.Getenv("SPACES_PUBLIC_URL"),
	}
	values := []string{spaces.Endpoint, spaces.Region, spaces.Bucket, spaces.Key, spaces.Secret}
	configured := 0
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			configured++
		}
	}
	if configured > 0 {
		if configured != len(values) {
			logger.Fatal("SPACES_ENDPOINT, SPACES_REGION, SPACES_BUCKET, SPACES_KEY, and SPACES_SECRET must be configured together")
		}
		storage, err := insider.NewSpacesAssetStorage(spaces)
		if err != nil {
			logger.Fatal(err)
		}
		return storage
	}
	if !demoMode {
		return nil
	}
	storage, err := insider.NewLocalAssetStorage(env("INSIDER_UPLOAD_DIR", "target/uploads"), baseURL)
	if err != nil {
		logger.Fatal(err)
	}
	return storage
}

func seedContent() []*insider.Publication {
	now := time.Now().UTC()
	author := insider.Author{PersonID: "seed-nifty", PublicID: "niftynei", Name: "niftynei", ProfileURL: "https://btcpp.dev/whois/niftynei"}
	makePublication := func(id, slug, title, dek, body string, kind insider.ContentKind, tags []string, age time.Duration) *insider.Publication {
		published := now.Add(-age)
		series := insider.SeriesDeepDives
		if kind == insider.KindPodcast {
			series = insider.SeriesPodcasts
		}
		return &insider.Publication{ID: id, Slug: slug, Kind: kind, Status: insider.StatusPublished, Access: insider.AccessPublic, Series: series, Title: title, Dek: dek, Markdown: body, HTML: string(insider.RenderMarkdown(body)), Tags: tags, Authors: []insider.Author{author}, CreatedAt: published, UpdatedAt: published, PublishedAt: &published}
	}
	leadBody := "## Defaults are where coordination lives\n\n" +
		"Protocol work is often described through consensus changes. In practice, the day-to-day network is shaped just as much by defaults, relay policy, and the operational judgment encoded in releases.\n\n" +
		"> The most consequential interface is often the one nobody has to configure.\n\n" +
		"That makes release review a product discipline: read the diff, test the migration path, and explain the tradeoffs in language operators can act on. Even a compact option such as `mempoolfullrbf=1` can carry broad network consequences.\n\n" +
		"A policy-default change can look deceptively small in a patch:\n\n" +
		"```diff\n-static constexpr bool DEFAULT_FULL_RBF{false};\n+static constexpr bool DEFAULT_FULL_RBF{true};\n```\n\n" +
		"The C++ surface that consumes the option can remain deliberately narrow:\n\n" +
		"```cpp\nbool accepts_replacement(const Options& options)\n{\n    return options.full_rbf;\n}\n```\n\n" +
		"## What to watch\n\n" +
		"- Changes that affect transaction propagation\n- New observability for node operators\n- Defaults that make safe behavior easier\n\n" +
		"The interesting story is not a single flag. It is how maintainers keep a distributed system legible while it keeps moving. Read more from [niftynei on bitcoin++](https://btcpp.dev/whois/niftynei)."
	lead := makePublication("seed-1", "bitcoin-core-30-policy-surface", "The policy surface is the product", "What Bitcoin Core 30 tells us about defaults, relay policy, and the quiet work of coordination.", leadBody, insider.KindArticle, []string{"bitcoin core", "protocol", "review"}, 4*time.Hour)
	second := makePublication("seed-2", "last-week-in-bitcoin-37", "Last week in Bitcoin: issue 37", "A field guide to the releases, proposals, and conversations worth carrying into this week.", "## Highlights from the Bitcoin developer ecosystem\n\n- A new release candidate gives operators a clean window for testing.\n- Wallet developers converge on a smaller, sharper interoperability test matrix.\n- Researchers publish new measurements of transaction relay behavior.\n\n## On our radar\n\nGood infrastructure work compounds quietly. This week, the useful signal is in careful testing and better shared tools.", insider.KindArticle, []string{"weekly", "roundup", "bitcoin"}, 7*24*time.Hour)
	podcast := makePublication("seed-3", "insider-podcast-keys-and-coordination", "Keys, coordination, and the human layer", "A conversation about signing infrastructure and the social systems around it.", "## About this episode\n\nWe talk with builders working on safer signing systems: what belongs on a device, what belongs in policy, and what still depends on careful human coordination.\n\n## Chapters\n\n- 00:00 — The threat model\n- 12:40 — Remote signing without remote trust\n- 31:15 — Designing recovery people can actually use", insider.KindPodcast, []string{"podcast", "security", "signing"}, 14*24*time.Hour)
	podcast.Media = &insider.Media{URL: "https://cdn.btcpp.dev/insider/demo-episode.mp3", MIMEType: "audio/mpeg", Bytes: 42880000, Duration: 48*time.Minute + 12*time.Second}
	video := makePublication("seed-4", "lightning-liquidity-deep-dive", "Lightning liquidity, from first principles", "A bitcoin++ session on channels, flow, and the operational decisions hidden beneath a payment.", "## Watch the session\n\n[Watch Lightning Liquidity Deep Dive on YouTube](https://www.youtube.com/watch?v=voEbAeS_B5w \"youtube-embed\")\n\n## Field notes\n\nLiquidity is not a static balance. This session traces how channel topology, direction, and time shape the payments a node can actually carry.", insider.KindVideo, []string{"video", "lightning", "liquidity"}, 20*time.Hour)
	video.Series = insider.SeriesFridayShow
	return []*insider.Publication{lead, video, second, podcast}
}
