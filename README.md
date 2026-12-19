# bitcoin++ Insider

The first-party publishing home for `insider.btcpp.dev`. One Markdown source becomes a web story, a formatted email, a Nostr long-form event, an X announcement, and—when audio is attached—a podcast episode.

This repository is an executable first vertical slice, not a static mockup. It includes:

- public home, article, member-gated article, archive search, and share surfaces, preserving Substack-style `/p/{slug}` article URLs;
- a newsroom-style front page with a bitcoin++ headline ticker and a muted autoplay player sourced only from public Video publications;
- automatic 1200 × 630 JPEG link previews for articles, dispatches, videos, podcasts, and the homepage, with Open Graph/X metadata and a private saved-preview panel in the editor;
- server-rendered 15% previews (or an explicit editor cut) for protected articles, with no hidden full-body or media payload;
- editor-configured public-release campaigns where $2.10 article unlocks and attributed $210 annual memberships count toward a transparent, permanent open-access target;
- a role-gated editorial studio: reporters edit all posts and schedule their own, contributors edit assigned posts with approval for changes to scheduled or published content, and editors manage all posts;
- a shared reporter/editor story board at `/studio/board`: capture ideas, assign people and draft deadlines, keep private reporting notes, create linked drafts, and track review/scheduling/publication automatically; the same planning workflow is available at `/api/v1/stories`;
- a [scoped editorial API](docs/editorial-api.md) for reporter/editor drafts, proposed revisions, schedules, Markdown exports and aggregate analytics, with optimistic concurrency and an OpenAPI contract;
- [aggregate reach reporting](docs/reach.md) for authors, contributors and editors: daily bar charts with 7/30/90-day ranges, anonymous article/preview counts, estimated email open rates, and optional X impression snapshots;
- a [subscriber API](docs/subscriber-api.md) for account-owned membership and renewal status, retry-safe renewal cancellation, versioned newsletter preferences and payment receipts;
- bitcoin++ OAuth Authorization Code + PKCE sign-in, persistent Postgres sessions, and automatic profile bylines;
- fixed-term membership and explicitly consented recurring Stripe checkout, billing status, and cancel-at-period-end management;
- editor asset uploads with automatic Markdown insertion for images, video, audio, and documents;
- explicit X-post embeds with canonical fallback links for email and script-blocked browsers;
- responsive, lazy-loaded YouTube embeds using Privacy Enhanced Mode with email fallback links;
- direct YouTube publishing to a separately authorized Insider channel, with resumable video uploads, processing status, and existing editorial permissions;
- article-level Lightning tips with an immediate QR checkout, wallet links, and optional WebLN/Alby payment;
- HTML email rendering and privacy-preserving, first-party open tracking;
- NIP-23 long-form payload generation and durable delivery state;
- a Substack-compatible mixed discovery feed at `/feed` plus an Apple-compatible podcast feed with stable GUIDs and enclosures;
- related-story recommendations;
- PostgreSQL persistence with weighted full-text and typo-tolerant search;
- private, append-only author earnings preferences, including a prospective 100% OpenSats direction for the future revenue-share program;
- a dedicated shared-mailer handoff with background provider-result reporting, native X announcements, and exact NIP-23 events approved through the bitcoin++ managed Bunker with per-relay retries.

The app runs with an in-memory fixture store by default. Set `INSIDER_DATABASE_URL` to enable Postgres and automatic migrations. Transactional confirmations, editorial test messages, payment receipts, and receipt adjustments are durably queued in Insider before the shared mail transport is contacted; the scheduler leases and retries those jobs with stable idempotency keys.

The story board uses migration `009_story_board.sql` to backfill existing posts
and create a card automatically for each new post. Story planning is private to
reporters and editors. Linked stages follow the real publication status; board
assignment never grants scheduling or contributor permissions. See the
[story API contract](docs/editorial-api.md#shared-story-board) for filters,
conditional updates, draft creation, and archive controls.

Link-preview images are rendered in Go with embedded fonts, so deployment needs no browser or external image service. Published stories expose `/p/{slug}/social.jpg`; the homepage uses `/social/site.jpg`. Metadata includes a version derived from public headline, summary, artwork URL, format, byline, and date. Pending revisions stay private, and unpublished posts return 404 even after an image was cached. Cover images support JPEG, PNG, WebP, and the first GIF frame; absent, unsupported, or unreachable artwork gets a branded fallback. Remote fetches have byte/pixel/time limits and reject private-network destinations. Changing the renderer requires bumping `socialCardDesign` to refresh sharing URLs.

The target product boundary keeps the entire reader relationship at `insider.btcpp.dev`: Insider owns content, effective membership, paid and policy access grants, one-time article access, campaigns and a synchronized email-preference projection. bitcoin++ owns central email contacts and scoped newsletter preferences, and supplies identity and shared commerce. New Insider signups create or link a bitcoin++ account after email confirmation, with the existing default avatar. The central passwordless preference page is for management without signing in, not accountless signup. See [email directory integration](docs/email-directory.md). Its private account dashboard receives only a minimal projection with an explicit `none`/`free`/`paid` subscriber tier and coarse `subscribed`/`not_subscribed` newsletter status. Public `/whois` recognition uses separate badges issued by the bitcoin++ Insider organization and independently accepted or added by the person; badges never authorize content. See [the shared billing boundary](docs/billing.md) and [current integration setup and limits](docs/integrations.md).

For protected stories, “Set preview end” inserts `<!--insider-preview-->` at the editor cursor. The server uses that boundary only when valid content exists on both sides; otherwise the publication cannot be saved. Stories without it use the safe 15% default. A breaking/security story cannot be scheduled or published as permanently member-only until an editor explicitly acknowledges that policy choice; setting a later public release removes the requirement.

## Run locally

With Go 1.25+:

```sh
DEMO_MODE=true go run ./cmd/insider
```

The supported development environment is the Nix shell. It includes Go, PostgreSQL tooling, Node/npm, Playwright MCP, `just`, and `ripgrep`:

```sh
cp .env.example .env
nix develop
just setup
just run
```

Run any one-off command inside the same pinned environment without entering an interactive shell:

```sh
nix develop -c just check
nix develop -c just mcp-playwright
```

`just setup` installs the exact npm dependency versions from `package-lock.json`. Playwright MCP uses the locally installed package and the host Google Chrome application; its Node runtime and launcher execute inside the Nix shell. See [Codex browser setup](docs/codex-browser.md) for the persistent MCP registration.

Open <http://localhost:8890>. `DEMO_MODE=true` provides a local editor identity and must never be enabled in production.

Useful commands:

```sh
just test
just check
just build
```

## Beta deployment

`beta.btcpp.dev` follows the same Docker-free DigitalOcean pattern as the
bitcoin++ accounts service: OpenTofu provisions a Droplet, protected data
volume, firewall, and DNS record; `nixos-anywhere` installs the pinned NixOS
system; later releases are immutable Nix closures activated over SSH. The host
runs one Insider process behind nginx/ACME and a local PostgreSQL 18 service.
PostgreSQL is dumped to an encrypted private off-host restic repository every
six hours; every uploaded snapshot is downloaded and restored into a disposable
database before the backup is marked successful.

See [the beta deployment runbook](docs/deployment.md) for the first deployment,
required credentials, GitHub Actions release setup, backups, and the eventual
`insider.btcpp.dev` cutover.

## Production configuration

Register a confidential OAuth client in the bitcoin++ account dashboard. Use
`https://beta.btcpp.dev/auth/callback` for beta and
`https://insider.btcpp.dev/auth/callback` after cutover. Allow
`identity:self:read`, `profile:self:read`, and `offline_access`. Existing clients
need `offline_access` added before deploying remembered sign-in; readers approve
that additional permission once. Copy `.env.example`,
generate a random `SESSION_SECRET`, disable demo mode, and configure:

```text
BASE_URL=https://insider.btcpp.dev
BTCPP_BASE_URL=https://btcpp.dev
BTCPP_OAUTH_CLIENT_ID=...
BTCPP_OAUTH_CLIENT_SECRET=...
BTCPP_TIP_ENDPOINT=https://btcpp.dev/api/internal/insider/tips
BTCPP_TIP_TOKEN=...
BTCPP_ARTICLE_PURCHASE_URL=https://btcpp.dev/insider/purchase
BTCPP_COMMERCE_CHECKOUT_ENDPOINT=https://btcpp.dev/api/internal/insider/checkouts
BTCPP_COMMERCE_MANAGEMENT_ENDPOINT=https://btcpp.dev/api/internal/insider/subscriptions
# Enable after shared commerce and lifecycle delivery have been rehearsed.
INSIDER_RECURRING_MEMBERSHIP_ENABLED=false
BTCPP_COMMERCE_TOKEN=...
# Separate inbound secret used by shared commerce when it reports verified settlement.
INSIDER_COMMERCE_FULFILLMENT_TOKEN=...
MAILER_ENDPOINT=https://mailer.example.com
MAILER_FROM="bitcoin++ Insider <insider@example.com>"
MAILER_DOMAIN=example.com
MAILER_SECRET=...
BTCPP_PROJECTION_ENDPOINT=https://btcpp.dev/api/internal/insider/subscriber-projections
BTCPP_PROJECTION_TOKEN=...
INSIDER_DATABASE_URL=postgres://...
SESSION_SECRET=...
EDITORIAL_TIMEZONE=America/Chicago
SPACES_ENDPOINT=https://nyc3.digitaloceanspaces.com
SPACES_REGION=nyc3
SPACES_BUCKET=...
SPACES_KEY=...
SPACES_SECRET=...
NOSTR_BUNKER_URI=bunker://...
# Generate this independent NIP-46 client identity with `make nostr-client-key`.
NOSTR_CLIENT_SECRET=...
# Hex pubkey of the intended bitcoin++ Insider organization identity.
NOSTR_PUBLISHER_PUBKEY=...
NOSTR_RELAYS=wss://relay.damus.io,wss://nos.lol
# Optional OAuth 2.0 user token with tweet.write, tweet.read, users.read and media.
X_USER_ACCESS_TOKEN=...
DEMO_MODE=false
```

For beta, Terraform provisions dedicated media storage and `media.insider.btcpp.dev`
with managed HTTPS; `make install-environment` installs its generated media
settings. See [media deployment](docs/deployment.md#media-domain-and-storage).

The editor uploads directly to Spaces with a short-lived signed URL, so credentials never reach the browser or the Insider database. Configure the Spaces bucket CORS policy to permit `PUT` requests from `https://insider.btcpp.dev` with `Content-Type`, `Cache-Control`, and `x-amz-acl` request headers. Uploaded objects use immutable, random URLs under `insider/YYYY/MM/`. In demo mode, the same editor flow stores files beneath `target/uploads` and serves them from `/media/`.

Writers add an X post with the editor control rather than raw HTML. Insider stores a normal Markdown link marked `"x-embed"`, renders a readable canonical link in email, and loads X's widget script only on an accessible article page containing an embed. This is intentionally explicit because viewing an embedded post makes a third-party request to X.

YouTube videos work the same way with a `"youtube-embed"` marker. Normal watch, short `youtu.be`, Shorts, live, and embed URLs are normalized to a canonical watch URL; the web player uses `youtube-nocookie.com`, is lazy-loaded, and leaves the watch link visible for email clients that remove iframes.

Fenced code blocks should carry their language after the opening backticks—for example, `diff` for a patch and `cpp` for C++. Insider displays that annotation in the code-block header and preserves it as a `language-*` class in web and email HTML. Diff fences additionally distinguish metadata, hunks, additions, and deletions visually.

The writing canvas uses the full page width. **Settings & publishing** opens a separate dialog for metadata, audience, distribution, scheduling, contributors and delivery actions. The popup becomes a full-screen view on mobile; **Back to writing** or Escape returns to the same unsaved draft. Save works from either view, and validation opens the view containing the first invalid field. Without JavaScript, the settings remain available below the article.

The editor’s **Markdown** tab copies or downloads a complete `.md` document, including unsaved edits. YAML front matter carries the title, subtitle, slug, type, series, authors, tags, cover and alt text, access policy, timestamps, media enclosure and podcast GUID. Studio exports also carry destinations, email settings, contributor names and pending-review status. Change the fields in the editor to update this read-only document; exporting does not save, schedule or publish it. All exported dates use UTC. Media remains linked, so moving the document does not copy the media files.

Published articles’ `/p/{slug}/source.md` links use the same format with public metadata. Protected readers receive a marked preview without the full body or primary media URL; editorial settings, account IDs and pending revisions never enter public downloads. `body_sha256` identifies the exact exported body after the front matter; `X-Canonical-Markdown-SHA256` identifies the full saved body, and `Content-Digest` covers the complete HTTP document. These are portable exports; front-matter import is not implemented.

The newest published, open-access Video publication supplies the front-page video desk. It may use either an uploaded video attached in Publication settings or a YouTube embed; uploaded Video and Podcast files automatically fill those primary-media fields. The player starts muted and inline where browser and reader preferences permit, retains controls, and falls back to click-to-play for reduced-motion or data-saving users. Subscriber/member video is deliberately ineligible so the homepage cannot leak protected media.

For direct YouTube publishing, attach an original video to a **public Video** post and select **YouTube** in “Publish to.” An editor connects the separate Insider channel at `/studio/youtube`. Uploading begins when the story publishes; YouTube remains private until processing completes, then publishes through the same delivery queue. Studio retains the video link and resumable upload progress. See [YouTube setup](docs/integrations.md#youtube) for configuration. Audio-only podcast conversion and the [V2 Shorts editor](docs/roadmap.md#v2-shorts-editor) are separate work.

Studio's Publications desk (`/studio`) has searchable All, In progress, Drafts,
In review, Upcoming, Published, and Digests views. Upcoming shows web publication
and separate email times in the editorial timezone, including future email sends
for stories already on the website. Contributors see only assigned stories.

The publication calendar (`/studio/calendar`) offers month, week, and agenda
views, with search, destination filters, date navigation, and an in-app schedule
editor. Each card names one destination: Website, Email, Nostr, X, YouTube, or
Podcast RSS. Only selected destinations appear, plus the canonical website and
the automatic RSS feed for public podcasts. Emails with a separate send time get
their own slot. YouTube slots indicate upload start, with publication following
processing. Completed external sends use delivery evidence; canceled sends are
omitted, and queued retries use their next attempt time. All times use the
editorial timezone. Enabled weekly digest schedules appear as recurring email
slots using the scheduler's daylight-saving rules; empty weeks may be skipped.
On phones, the month overview is paired with a readable agenda. Calendar access
uses the same reporter/editor and assigned-contributor permissions as the list.
Click a card to inspect delivery status, change website/email times and selected
destinations, or return a scheduled post to draft. Editors can change any story's
schedule; reporters can change their own. Published posts and pending revisions
open read-only details. Changes requiring a new Nostr signature must explicitly
be saved for approval, removing the active schedule until approved and scheduled
again in the full editor. Calendar saves check CSRF and the current version.
Recurring slots let editors change or pause all future weekly rounds; generated
campaigns retain their existing schedules. Without JavaScript, cards link to the
full editor or digest settings.

Editors configure automatic weekly roundups at `/studio/digests`; reporters can
view the schedules. Each eligible stream (Deep dives, Interviews, Podcasts) has
its own enabled switch, weekday, and send time. Schedules start paused, with
Friday at 09:00 as the suggested setting. The same scheduler that publishes posts
generates each digest and queues its email atomically. A digest includes titles,
public summaries, access labels, and links for published posts selected for email
in that stream. It never copies article bodies, protected media, or pending edits.
Subscriber-only story links preserve passwordless subscriber access.

`as_published` means **Each new post** in the reader preferences: one email per
post, at its configured send time. `weekly_digest` readers instead receive their
stream's weekly roundup. Empty weeks are skipped; downtime produces one catch-up
roundup. Disabling a recurring schedule stops future generation; a queued digest
can be canceled separately from its details page. Existing audience freezing,
unsubscribe, account erasure, retries, reporting, and provider suppression apply.
Digests appear in Studio and the editorial API as read-only `kind=digest` records,
but never in the public archive, search, RSS, or public article URLs. Migration
`008_weekly_digests.sql` adds recurring schedules and the email-only digest kind.

When `BTCPP_TIP_ENDPOINT` and `BTCPP_TIP_TOKEN` are configured, accessible articles with linked authors show a Lightning tip control. The article's contribution button opens an amount picker, then displays the OpenNode invoice QR as soon as it is created. Readers can scan it, open a wallet, copy the invoice, or explicitly choose a connected WebLN/Alby wallet. Closing or reloading the page reuses the current attempt; expired invoices can be replaced. There is no separate enable switch.

Confirmed total sats also appear in the article details and on article cards across the home page, search, section and author archives, podcasts, and recommendations. These include historical payments, exclude pending and refunded tips, and update after confirmed payment. Deploy the companion bitcoin++ `tip-totals` endpoint and migration `200_insider_tip_totals.sql` first; the existing service token is reused and no payment backfill is needed. Until the service is available, totals stay hidden instead of displaying a false zero.

The bitcoin++ payment service receives tips into its existing OpenNode account and verifies settlement directly with OpenNode, including after the reader closes the page. By default, 20% of the gross tip accrues to the authors, split equally before payment fees. Global administrators manage the default at **Studio → Tip settings** (`/studio/settings/tips`). Editors customize a piece's author pool and individual shares through **Settings & publishing → Lightning tips → Manage author tip shares**. Each invoice freezes its policy version and exact satoshi allocation, so later settings changes never rewrite existing invoices or earnings. Authors can see verified accruals and reversals in **Earnings**; withdrawals are not implemented. Tips do not grant membership access.

Deploy bitcoin++ migrations `194_insider_article_tips.sql` and `195_insider_tip_earnings.sql` and the companion routes before this checkout. Insider migration `023_tip_share_policy.sql` stores the settings history. Accounts classification and payment-health API coverage still need integration; see [the service contract](docs/btcpp-integration.md#7-article-tip-payment-service).

`BTCPP_ARTICLE_PURCHASE_URL` is an optional transitional fallback. The implemented target handoff uses `BTCPP_COMMERCE_CHECKOUT_ENDPOINT` plus `BTCPP_COMMERCE_TOKEN`: Insider selects the product, article allocation, signed-in bitcoin++ person, return URLs, provider, quote expiry, and optional public attribution, then asks shared commerce to revalidate the product and create an idempotent provider checkout. Shared commerce reports verified settlements to `POST /api/internal/commerce/open-access` with the separate `INSIDER_COMMERCE_FULFILLMENT_TOKEN`. Browser success redirects never change access. The same boundary powers the $21 one-month and $210 one-year fixed terms at `/account`. With `INSIDER_RECURRING_MEMBERSHIP_ENABLED=true`, readers can explicitly choose automatic card renewal and manage cancellation on Insider. See [integration configuration](docs/integrations.md) for shared lifecycle delivery and rollout requirements.

Every accepted settlement stores canonical provider facts as a private Insider receipt, sends an Insider Edition-branded transactional email without an editorial open tracker, and exposes a printable receipt from `/account`. The merchant name is supplied by shared commerce configuration rather than invented by the editorial application. Lightning receipts retain the settled sat amount and USD quote time. Receipt delivery never changes newsletter consent.

Editors can enable a reader-funded release for a member article in Studio. The launch price for an individual article is fixed at $2.10; the public-release target is the greatest of ten $210 annual memberships, 1,000 article purchases, or documented production cost plus 25%. Each qualifying purchase is appended to Insider's campaign ledger; crossing the target changes the canonical publication to public atomically and it is never silently re-locked after a reversal. The companion shared-commerce checkout and verified Stripe/OpenNode settlement dispatch are implemented in the isolated `btcpp.dev` worktree. Production still requires secrets, full refund/reversal handling, and a staging payment rehearsal. Demo mode settles these actions locally for UI testing.

Writers can record a private, versioned preference at `/studio/earnings` to retain their future eligible earnings or direct 100% to OpenSats. This records intent only: the author revenue percentage, accrual ledger, charity verification, and payouts are V2 work. Every future accrual must snapshot the active instruction so later changes are not retroactive. bitcoin++ remains responsible for verified payees, payout rails, tax documentation, withholding, and reporting; the setting makes no promise about the author's tax treatment or eligibility for a charitable deduction.


Insider creates and verifies recipient-specific opaque article links against its local stream consent, producing a one-hour free-subscriber session only while a stream targeted by that publication remains subscribed. The URL contains no email or person ID, expires after 14 days, and can never grant member access.

`PUBLISH_WEBHOOK_URL` is optional and handles explicitly selected X jobs. If it is absent, X deliveries remain visibly marked `waiting_configuration`; the web publication and public podcast feed still publish. The webhook receives the publication and canonical URL, with protected content reduced to the server-generated preview before it leaves this public syndication boundary. The adapter should return a 2xx only after durably accepting its own job.

Nostr does not use that generic webhook. Configure `NOSTR_BUNKER_URI`, a dedicated `NOSTR_CLIENT_SECRET`, the expected `NOSTR_PUBLISHER_PUBKEY`, and `NOSTR_RELAYS` together. After an editor saves the exact final content, access level, URL, and publication time, Studio requests a one-item approval from `bunker.btcpp.dev`. Insider verifies and stores the signed kind-30023 event, and the outbox publishes those already-signed bytes to the configured relays at `publish_at`. Any material edit makes the approval visibly stale. Protected articles sign only the same public-safe preview readers can see; the organization `nsec` never enters Insider.

Publication and delivery state live in PostgreSQL. Publishing commits the canonical web record and one outbox row per selected destination atomically. Leased workers, idempotency keys, retry/backoff, cancellation, and automatic repair make scheduled work safe across restarts and multiple app instances. `EDITORIAL_TIMEZONE` controls what editors type and see; all scheduled instants are persisted in UTC.

See [the architecture](docs/architecture.md), [the visual system](docs/design.md), [the shared billing boundary](docs/billing.md), [the required btcpp.dev changes](docs/btcpp-integration.md), and [the delivery roadmap](docs/roadmap.md).

The [Substack importer](docs/substack-import.md) validates exports, rehearses
changes in a rolled-back database transaction, and applies reviewed articles and
reader preferences without sending historical content.

## Verification

```sh
go test ./...
go vet ./...
```

The tests cover Markdown, member-preview redaction and entitlements, X-post, YouTube, embedded-media safety, authenticated asset uploads, author/editor permissions, opaque tracking tokens, protected NIP-23 payloads, podcast feed enclosures/GUIDs, recommendation ordering, and a complete browser-level HTTP create-draft flow.

Transactional mail goes directly to the shared mailer queue using `MAILER_ENDPOINT`,
`MAILER_SECRET`, `MAILER_FROM` and `MAILER_DOMAIN` (all four together). The endpoint
is the HTTPS origin without an API path; HTTP is allowed only for loopback tests.
Queue acknowledgement means accepted for delivery, not delivered to the inbox.
The durable local outbox retries with the same message identity after an ambiguous
response. The removed bitcoin++ transactional relay is no longer supported.
Campaigns also use direct mailer jobs and `/job-status` reporting. Recipient
suppression is checked through `/recipient-status`; the old campaign and audience
relay settings are removed. Editor cancellation after queue acceptance uses a durable suppression outbox.
Subscriber pauses and unsubscribe changes use the same durable propagation.
One-click unsubscribe is implemented with a separate campaign-scoped signed
POST link. The connected queue rehearsal below passes; provider verification of DKIM-signed
unsubscribe headers remains a launch blocker.

### Connected mailer queue rehearsal

Build the integration-only fixture from mailer branch `codex/alerts-mailer`
(verified at `c3680d4`):

```sh
go build -tags=integration -o /private/tmp/insider-mailer-fixture ./cmd/queue-fixture
```

Then run in the Insider development environment:

```sh
INSIDER_MAILER_FIXTURE_BINARY=/private/tmp/insider-mailer-fixture go test -race ./internal/insider -run 'TestConnectedMailerCampaign(Closure|RetryAndUnsubscribe)' -count=1 -v
```

This opt-in test starts the actual queue API on loopback with disposable SQLite,
using Insider's memory store and real HTTP adapters. It drops the first job and
suppression acknowledgements, restarts the queue, replays the original message,
and checks there is exactly one canceled queue row. It then begins account deletion,
drops an erasure acknowledgement, restarts again and verifies that replay cannot
restore the erased newsletter, account-owned receipt or pre-link confirmation content. It also verifies campaign
status aggregation and the one-click unsubscribe route. It never starts provider
delivery. PostgreSQL persistence has separate integration tests; real inbox
arrival, provider feedback and DKIM/header coverage require a provider rehearsal.
