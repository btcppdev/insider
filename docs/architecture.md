# Architecture

## Ownership boundary

`btcpp.dev` remains the system of record for people, OAuth identity, public profiles, and global editorial roles. Shared bitcoin++ infrastructure may retain provider credentials, financial records, delivery addresses, and global mail suppression. Insider is the product authority: it owns publications, schedules, rendered content, memberships, access grants, one-time article access, newsletter consent and streams, notification preferences, subscriber tokens, syndication state, search documents, and content analytics.

That boundary prevents a second identity system without giving the account website ownership of the Insider relationship. Insider checks identity and global roles returned by bitcoin++ OAuth, stores the stable bitcoin++ person ID plus a display snapshot for durable bylines, and loads access and subscription state from its own database. Article-specific collaborators and administrative grants are local Insider records.

Reporters can view and edit all posts, but can schedule and publish only their own. Contributors can access only assigned posts and cannot schedule or publish. Their edits to scheduled or published content remain private revisions until a reporter or editor approves them; approval of a scheduled revision returns it to review for rescheduling. Assignment checks and optimistic version checks run under the same database lock as editorial saves.

```text
                    ┌──────────────────────────┐
                    │        btcpp.dev         │
                    │ identity · roles · profile │
                    │ paid/free Insider status │
                    └────────────┬─────────────┘
                                 │ OAuth identity / status projection
                                 ▼
┌──────────────┐  Markdown  ┌──────────────────────────────┐
│ writer/editor├───────────►│      Insider product DB      │
└──────────────┘             │ content · grants · consent   │
                             │ streams · schedule · outbox  │
                             └─────────────┬────────────────┘
                                           │ policy-resolved jobs
                 ┌────────────────┬────────┼───────────┬──────────────┐
                 ▼                ▼        ▼           ▼              ▼
              Web/SEO       Shared mail  Nostr      X post       Podcast RSS
                              delivery     30023      + link      Apple/Spotify
                 ▲
                 │ verified fulfillment events
        ┌────────┴─────────────────────────┐
        │ shared bitcoin++ commerce        │
        │ orders · payments · refunds      │
        │ Stripe · OpenNode · future CLN   │
        └──────────────────────────────────┘
```

All reader-facing membership, billing, newsletter, notification, and purchase controls are rendered at `insider.btcpp.dev/account`. Insider calls commerce and delivery infrastructure server to server; the private bitcoin++ account dashboard only shows the projected `none`/`free`/`paid` subscriber tier, coarse newsletter status, and a “Manage on Insider” link. Paid tier and newsletter consent remain independent.

The status projection never makes subscription information public. The Insider organization inside bitcoin++ issues explicit free- or paid-subscriber badges, and each person independently accepts or adds a badge through the bitcoin++ badge system before it appears on `/whois`. Badges are public recognition, not authorization evidence.

## Publication workflow

Writers can create drafts and submit them for review. Editors can edit, schedule, and publish. A PostgreSQL transaction makes the canonical web state visible and inserts one outbox row per selected destination. Stable idempotency keys make retries safe and prevent a worker interruption from creating two logical deliveries.

Workers claim ready jobs with `FOR UPDATE SKIP LOCKED` and a bounded lease. Expired leases are recoverable after a crash, failures use capped exponential backoff, and cancellation wins over a late worker result. A repair pass recreates a missing selected delivery if a process ever observes a published article with an incomplete outbox. Web is the canonical first destination; email, Nostr, and X proceed independently after it is visible. Podcast RSS reflects the committed public web record and needs no external delivery job.

External delivery is deliberately configuration-gated. A missing credential is `waiting_configuration`, not a silent success. Failed deliveries retain a bounded error and attempt count for the studio. The editor selects destinations and email streams, may schedule email independently of web publication, sees the editorial timezone and resolved UTC instant before saving, and may cancel a pending external job. Mailer acceptance, publication, delivery, bounce, complaint, and estimated open are distinct states.

## Member-content boundary

For an unauthenticated reader or a signed-in reader without access, the article handler parses the canonical Markdown on the server and constructs new escaped HTML containing only the portion before a valid editor preview marker, or the first 15% of reader-visible words when no marker exists. It then clears Markdown and media from the response model. The remainder is never rendered into HTML, a script payload, a hidden node, or a media URL, so CSS removal and view-source cannot reveal it. The marker is stripped from full web, email, and syndication output.

Breaking and security tags create a second editorial guardrail. A permanently member-only story with one of those tags cannot be scheduled or published until an editor persists an explicit acknowledgement; setting `public_at` makes it a timed early-access story and removes that requirement.

Member responses use `Cache-Control: private, no-store`, `Vary: Cookie`, and `X-Robots-Tag: noarchive`. Insider grants access from its local audited access records: any active membership grant or an active entitlement for the exact publication ID is sufficient. Grants may come from verified commerce, a manual complimentary term, a promotion/trial, a legacy Substack import, or a bitcoin++ ticket/contributor benefit. The optional one-time checkout link is produced only when the commerce handoff is configured.

The boundary also applies to public discovery and syndication. Protected body text is excluded from the public search index. Generic outbound webhooks and NIP-23 events receive only the same preview plus a canonical continuation link; public podcast RSS omits protected enclosures. Insider creates a frozen, consent-aware recipient snapshot and hands it to a separate authenticated shared-mail delivery contract. Public and free-subscriber campaigns receive their full authorized body, while member campaigns receive only the preview and member continuation link. The generic publication webhook always stays public-safe.

A verified public-access fulfillment appends a campaign event, creates any buyer article/membership grant, and updates campaign progress in one transaction. Crossing the target permanently changes the article's effective access. Each contributor may opt into a presentation-safe bitcoin++ identity snapshot; centralized labels show one named/private contributor directly or aggregate a collective release as `Open access · Funded by N readers`, while the article page carries the full opted-in contributor roll. Public credit is distinct from authorship, subscriber status, and bitcoin++ organization badges.

## Email and analytics

Email HTML is rendered from the same sanitized Markdown used by the article page. Insider owns stream consent, frequency, pauses, and unsubscribe history; it forms a frozen, deduplicated recipient snapshot after applying that local policy and the shared mailer's current global suppression state. The shared mailer transports the frozen campaign and returns provider outcomes. Each recipient gets a random opaque open token; only its hash is stored. The pixel endpoint records campaign-recipient linkage, event time, and a hashed user agent—never an email address, cookie, or IP address in the request URL or open event.

Subscriber-only mail replaces the canonical article link with a second random token whose hash is stored by Insider. Insider verifies it locally for a one-hour subscriber session and rechecks current consent for the campaign's streams. Tokens expire after 14 days, this path cannot satisfy member access, and no email address or person ID appears in the browser URL.

X-post embeds are stored as ordinary canonical Markdown links with an `x-embed` title marker. Email clients and script-blocked browsers retain that link. Accessible web articles enhance it with X's widget; the third-party script is omitted from every page without an embed and from gated article responses when the reader is not authorized.

YouTube embeds use the same model with a `youtube-embed` marker. URLs are normalized to a video ID, web articles render a lazy `youtube-nocookie.com` iframe, and a canonical watch link remains alongside it for email clients. Unauthorized member previews contain neither the player nor its URL.

Open counts are approximate. Image proxying, privacy protection, and disabled images can create both false positives and false negatives. The dashboard must label them “estimated opens.” Honor the mailing-list unsubscribe state before scheduling, and document tracking in the privacy policy.

## Lightning article tips

The article uses native WebLN when a compatible wallet such as Alby injects a provider. Detection is passive; `enable()` and `sendPayment()` run only from the reader's explicit tip-button click. Readers without WebLN receive the same fresh BOLT11 invoice as a `lightning:` wallet link plus a copyable fallback.

```text
reader click ─► Insider same-origin tip API ─► btcpp.dev tip service
     │                                             │
     ├─ WebLN / Alby pays BOLT11                   ├─ OpenNode adapter (initial)
     └─ wallet link or copied invoice              └─ Core Lightning adapter (planned)
                           │
                           └──── poll verified settlement ───► paid UI
```

`btcpp.dev` owns provider credentials, rate limits, invoice records, settlement verification, attribution, and payout policy. The browser never contacts OpenNode or CLN and never chooses a recipient. Insider accepts `paid` only from the authenticated backend status endpoint, so changing the invoice provider does not change the reader-facing flow. LNURL, BOLT12 offers, and NIP-57 zap receipts are compatible future entry points into this service, not substitutes for its settlement ledger.

## Podcast distribution

The app hosts one public RSS 2.0 feed at `/podcast/feed.xml`. Each published podcast entry has a stable GUID and an enclosure with URL, MIME type, and byte length. Apple Podcasts and Spotify should each be connected to this feed once; subsequent episodes appear when they poll it. Audio hosting must support public `HEAD` and byte-range requests.

The general discovery feed deliberately preserves the current Substack reader contract. `/feed` is primary and `/feed.xml` is a compatibility alias; both advertise `/feed` as the Atom self URL. It returns the newest 20 publications, uses `/p/{slug}` for both item link and GUID, includes full sanitized HTML for public work and only the server-generated preview for protected work, and uses the enclosure for public podcast/video media or the cover image. `/p/{slug}` is the canonical article route while `/articles/{slug}` remains a service alias. Preserving imported slugs therefore preserves existing feed-reader identity and public backlinks through the cutover.

The general feed keeps the existing publication title, description, ownership fields, RSS/Atom/content/DC/iTunes/Google Play namespaces, and mixed article/audio shape. The dedicated podcast feed remains separate because it has podcast-directory metadata and must never expose a protected enclosure.

## Nostr

Public articles produce NIP-23 kind `30023` addressable events containing canonical Markdown. The stable `d` tag is the Insider slug; edits reuse it. Member articles instead emit the server-generated 15% preview, an `access=members` tag, and the canonical continuation URL. When Nostr delivery is selected, Insider freezes the public-safe event at scheduling time and asks the authorized editor to approve that exact event through the bitcoin++ managed NIP-46 signer. Insider verifies and stores the returned signed event; the outbound worker publishes it to configured relays only when `publish_at` arrives. Any relevant edit or schedule change invalidates the signature and requires approval again. The organization signing key never enters Insider. Images remain canonical CDN assets and may additionally emit NIP-94 metadata.

Partial relay acceptance remains retryable; subsequent attempts preserve acknowledgements and contact only the remaining relays for the same signed event.

Comments are intentionally out of scope. The website offers only native sharing and email. Nostr clients may still show network-level comments; Insider does not ingest or render them.

## Search

Postgres stores a weighted English `tsvector`: title (A), summary and topics (B), and public body text (D). Member-only body text is deliberately excluded. Search combines `websearch_to_tsquery` with trigram similarity over titles and summaries so exact technical terms rank well while small typos still return useful results. A future semantic reranker can be added without replacing this fast, transparent baseline.

## Security notes

- OAuth uses Authorization Code + S256 PKCE, state, short-lived attempts, secure HTTP-only cookies, and optional client-secret authentication.
- Every studio mutation is CSRF-protected.
- Raw HTML in Markdown is skipped; pages re-render from Markdown rather than trusting stored HTML.
- X embeds accept only HTTPS status URLs on an allowlist of X/Twitter hosts and use the widget's reduced-tracking flag. The privacy policy must still disclose the request to X.
- YouTube embeds accept only HTTPS video URLs from allowlisted YouTube hosts and use Privacy Enhanced Mode. The privacy policy must still disclose that playing or loading an embed can contact YouTube.
- Lightning invoices come from the server-side bitcoin++ adapter. Wallet permission is user-initiated, invoice links are reconstructed from validated BOLT11 strings, and browser-reported payment results do not grant credit.
- Insider resolves email recipients and uses a service-authenticated shared-mail delivery endpoint. X uses a native user-authorized API client or a separate authenticated, public-safe webhook. Native attempts persist before sending, and ambiguous results require review to avoid duplicate posts. Nostr uses an exact event approved through the managed Bunker and direct, receipt-recorded relay publication; the organization signing key never enters Insider.
- `DEMO_MODE` must be false in production.
- Postgres-backed deployments persist hashed session tokens and single-use OAuth PKCE attempts across replicas and deploys. OAuth sign-ins last up to 30 days, with current identity and roles checked every 15 minutes on use. OAuth access/refresh tokens are encrypted with an independently derived key from `SESSION_SECRET`, bound to the provider, client, person, and opaque session; neither cookies nor profile JSON contain them. A database row lock serializes refresh-token rotation across replicas. Logout, account deletion, and detected OAuth revocation end the session; provider outages deny stale authenticated access without discarding recoverable credentials. Email-link and demo sessions remain one hour. Demo sessions remain process-local.
