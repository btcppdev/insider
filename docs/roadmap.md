# Delivery roadmap

## December 1: podcast workflow (local; not deployed)

Studio now includes a Podcasts desk, editor-managed show settings and directory
links, compatible JPEG artwork, episode metadata, and bounded feed hosting checks.
Audio uploads populate primary media and browser-readable duration. Drafts can be
saved before audio is ready; scheduling still requires audio. The API and portable
Markdown carry the episode metadata. Real feed submission and playback checks in
Apple/Spotify remain after deployment. See [podcast publishing](podcasts.md).

## Product decisions

- Insider has one identity and one archive. `Last Week in Bitcoin`, `This Week in Bitcoin Core`, deep dives, interviews, podcasts, and the Friday show are series and email streams, not separate accounts or separate paid products.
- Content access and email delivery are independent. A member may turn off every email and keep access; buying a membership, ticket, or article never implies marketing consent.
- Important facts, breaking/security news, the base weekly briefings, standard podcast episodes, the Friday show, and eventual conference talk releases remain open. Original investigations, high-cost deep dives, research packages, extended interviews, and event dossiers are candidates for member access.
- Existing public URLs stay public after migration. Some new member-funded work may use a predictable member-first window and become public later.
- Basic stream, frequency, pause, and unsubscribe controls are available to every email subscriber. They are consent and deliverability features, not paid perks. Advanced custom digests may be tested later for members.
- One paid Insider membership unlocks all paid editorial work and bitcoin++ event benefits. Pay-per-article is an alternative for occasional readers, not another content tier.
- Launch the paid membership at $21 per month or $210 per year. The annual plan provides the same benefits and costs the equivalent of ten monthly payments; Lightning checkout quotes the current sat equivalent rather than fixing a sat-denominated price.
- Insider owns memberships, access grants, article purchases, newsletter consent/streams, notification preferences, and every reader-facing management screen. bitcoin++ supplies OAuth identity and shared commerce/delivery infrastructure, then receives only a minimal projection with explicit `none`/`free`/`paid` subscriber tier and coarse newsletter status for its private dashboard. Public recognition uses separately issued and accepted bitcoin++ Insider-organization badges.
- Paid access and policy access use the same audited Insider grant model. Complimentary terms, trials, Substack paid-through imports, ticket bundles, and contributor benefits must never be represented as fake Stripe/OpenNode payments.
- V1 Nostr publication uses the bitcoin++ managed signer at editorial scheduling time. Scheduling creates an item-specific authorization: the exact public-safe event—including its content, access representation, canonical URL, and publication timestamp—is approved and signed. Insider stores that signed item and publishes it later; it never holds the organization signing key or receives a broad unattended signing grant.

## December 1: draft collaboration and newsletter templates

Drafts now support separate suggestions with readable added/removed diffs,
passage comments and replies, resolved threads, and attributed writing history.
Authors/editors can apply proposals or restore earlier writing as a new version;
conflicting edits require another review. Reviewers can see their unsaved changes
and update their own suggestions. Reviewers cannot directly change the canonical
draft or approve revisions; those actions require the original author or an editor.

Studio Templates saves a newsletter's structure and distribution defaults, then
starts a fresh unscheduled issue for the current reporter. Placeholders are filled
in manually. Both features have API endpoints documented in
[the editorial API guide](editorial-api.md), and migrations 012–013.

## November 18: story board (local; not deployed)

The shared `/studio/board` now tracks Ideas → Assigned → Drafting → In review →
Scheduled → Published. Reporters and editors can capture pitches, assign people,
set draft deadlines, keep reporting notes, search/filter, and archive cards.
Existing articles appear automatically; converting an idea creates one linked
draft atomically and preserves its planning metadata. Later stages follow the
publication workflow. `/api/v1/stories` exposes equivalent versioned operations
using the existing read/write scopes. Migration `009_story_board.sql` backfills
existing posts and adds automatic cards for newly created posts.

## November 18: publication calendar (local; not deployed)

Studio has month, week, and agenda views with destination labels and filters,
separate email times, recurring digest slots, and a mobile agenda. Clicking an
entry opens an in-app schedule editor. Editors and owning reporters can change
times/destinations or return a story to draft; contributors have read-only schedule
details. Version checks prevent stale saves. Nostr timing changes require explicit
removal from the active schedule and renewed approval. Editors can also change or
pause future weekly digest rounds from the calendar. Independent social-channel
times remain a future enhancement: social jobs currently follow website publication.

## Existing V1 foundation

The repository and isolated `btcpp.dev` integration worktree now implement most of the launch-critical distribution path.

- Canonical Markdown articles and short posts, with Substack-compatible `/p/{slug}` URLs and `/feed` discovery
- bitcoin++ OAuth reporters, assigned contributors, editors, and automatic bylines; contributors' changes to scheduled or published posts remain pending approval
- Draft → review → scheduled → published workflow with a PostgreSQL outbox, leased workers, retries, cancellation, and repair
- Public/free-subscriber/member access states with an optional timed public release
- Homepage, story pages, sharing, recommendations, and Postgres search
- Newsroom-style front page with the shared bitcoin++ headline ticker, explicit access labels, and a muted autoplay desk for the newest public Video publication
- Explicit X-post embeds with email fallbacks and conditional widget loading
- Responsive YouTube embeds in Privacy Enhanced Mode with email fallback links
- Direct YouTube uploads to [@btc_insider](https://www.youtube.com/@btc_insider), with resumable delivery, processing checks and editorial scheduling permissions (implemented; Google authorization pending)
- Insider-owned contacts, double opt-in, six stream/cadence preferences, pauses, signed preference/article links, immutable campaign audiences, shared suppression resolution, formatted mailer handoff, and privacy-preserving estimated-open reporting
- Exact NIP-23 events approved through the managed bitcoin++ Bunker, stored with durable signing state, and delivered directly with per-relay receipts
- Podcast RSS suitable for one-time Apple/Spotify submission
- Analytics surfaces for recipient/open/view totals

Remaining launch dependencies are listed below. Persistent production sessions are implemented. Live provider configuration and staging rehearsals remain; Substack migration is deferred.

For migration, import posts with original slugs, publish times, canonical redirects, authors mapped to bitcoin++ person IDs, and stable podcast GUIDs. Import list consent into Insider with its original source and timestamp, link reusable bitcoin++ delivery contacts where available, and do not infer consent for addresses without it. Import paid-through terms as `legacy_import` grants rather than payment records.

## Current launch status and build order

November 18 weekly-digest checkpoint: automatic per-stream weekly generation now
uses the existing scheduler and email outbox. Editors set the weekday/time and
enable schedules in `/studio/digests`; schedules begin paused. Empty weeks are
skipped, missed weeks combine into one catch-up, and concurrent workers create
only one campaign per run. The Publications desk now has working status/search
filters, explicit web/email times, and recurring sends in its Upcoming view.
Generated digests are email-only, preserve subscriber links, and reuse frozen
audiences, retries, unsubscribe/suppression, and reporting. This checkpoint is
local implementation and testing; it has not been deployed to beta yet.

November 16 checkpoint: recurring membership checkout and cancellation, durable
billing lifecycle confirmations, Postgres login sessions, automatic mailer result
polling, per-relay Nostr retries, and native X announcements are implemented.
See [current integration setup and limits](integrations.md). This is local code
and fixture validation; live credentials and provider verification remain.
Substack migration is explicitly deferred. The dated entries below record earlier
checkpoints.

September 30 checkpoint: transactional receipts, refund adjustments, subscription
confirmations and editorial test emails now submit directly to the shared mailer
queue. `MAILER_ENDPOINT`, `MAILER_SECRET`, `MAILER_FROM` and `MAILER_DOMAIN` replace
the old transactional relay configuration. The immutable local outbox preserves
retry identity; success requires explicit queue acknowledgement. Full command and
internal race tests pass against fresh PostgreSQL database
`insider_direct_mailer_20260930` (log:
`/private/tmp/insider-direct-mailer-fresh-race-20260930.log`). This proves local
adapter/receipt behavior, not actual provider or inbox delivery. Newsletter
campaign transport, suppression/cancellation and campaign-result reporting still
need conversion from the removed central relay.

Campaign retry checkpoint (September 30): the worker now persists the outbound
campaign snapshot before provider I/O. Both stores fence snapshot creation by
worker, attempt and unexpired lease; retries recover the original body and signed
recipient links, and completion cannot overwrite the snapshot. Access is evaluated
at the frozen audience time. Full race tests pass against fresh PostgreSQL database
`insider_frozen_email_20260930`; log
`/private/tmp/insider-frozen-email-race-20260930.log`. This is preparation for the
remaining direct campaign queue conversion; the campaign relay is still present.

Direct campaign transport checkpoint (September 30): the website no longer calls
the removed campaign or audience relay. Each frozen recipient has a stable mailer
job with stored HTML/text, sender, domain and send time. Partial queue failures
retry the exact jobs. Mailer status lookup batches at 100 jobs, rejects missing or
duplicate results, and distinguishes queue/provider acceptance from delivery.
Suppression reads fail closed and cannot expand the locally authorized audience.
Full command/internal race tests pass against fresh database
`insider_campaign_direct_20260930`; log
`/private/tmp/insider-campaign-direct-race-20260930.log`. Durable cancellation and
unsubscribe propagation for queued jobs, one-click unsubscribe, actual queue
rehearsal and provider/inbox verification remain open. Earlier relay checkpoints
above are historical.

Campaign cancellation checkpoint (September 30): editor cancellation now works
for mailer-accepted campaigns. The same database operation records per-recipient
mailer suppression jobs, retried until acknowledged; a late failure cannot undo
an acknowledgement. The worker wakes after cancellation. Queue suppression cannot
recall provider-accepted or delivered mail. Full race tests pass on fresh database
`insider_cancel_mail_final_20260930`; log
`/private/tmp/insider-cancel-mail-final-race-20260930.log`. Subscriber preference
changes still need to enqueue these same markers atomically, including pause and
unsubscribe races; one-click unsubscribe and real-queue verification remain open.
The consolidated unshipped initial schema now includes the suppression outbox;
existing local fixture databases must be recreated, not checksum-bypassed.

Preference suppression checkpoint (September 30): pause, cadence and unsubscribe
changes now enqueue durable per-campaign stop requests in the same preference
transaction. Audience freezing serializes with subscriber changes and records stop
requests for stale recipient selections. The publisher checks local markers before
each queue request; resubscription never revives a stopped campaign job. Full race
tests pass on fresh database `insider_preference_stops_20260930` (log:
`/private/tmp/insider-preference-stops-race-20260930.log`), with targeted PostgreSQL
and pre-send suppression tests passing afterwards. One-click unsubscribe, connected
real-queue verification, provider rehearsal and account-deletion propagation still
need verification/implementation before launch.

One-click unsubscribe checkpoint (September 30): campaign jobs now carry a
separately signed unsubscribe URL scoped to the recipient and frozen campaign.
POST accepts URL-encoded or multipart `List-Unsubscribe=One-Click`, without login
or redirects. GET is non-mutating; expired/wrong-purpose/tampered capabilities
fail. Only the campaign's streams are unsubscribed, in the same transaction that
creates queued-message suppression. Full race tests pass on fresh database
`insider_one_click_verified_20260930`; log
`/private/tmp/insider-one-click-verified-race-20260930.log`. Provider rehearsal must
verify DKIM coverage of both unsubscribe headers per
[RFC 8058](https://www.rfc-editor.org/rfc/rfc8058). Account-deletion propagation and
a connected real-mailer rehearsal remain open.

Connected queue checkpoint (September 30): `TestConnectedMailerCampaignRetryAndUnsubscribe`
passes with race detection against the actual mailer fixture at `c3680d4`.
It proves recipient-status lookup, campaign submission, queue deduplication after
ambiguous acceptance, one-click suppression, retry after queue restart, suppression
of stale message replays and truthful queue-status aggregation. Log:
`/private/tmp/insider-connected-mailer-20260930.log`. The rehearsal uses Insider's
memory store and disposable mailer SQLite; it does not prove Insider process
restart or real provider/inbox delivery. See README for the reproducible command.
Account-deletion propagation and deployed/provider rehearsals remain open.

Deletion attribution foundation (September 30): the store can begin an idempotent
`account-deleted:{person_id}` event, retaining a pending deletion record and
removing public profile IDs/links/photos while keeping author/supporter names and
counts. PostgreSQL triggers prevent later article saves and contributor snapshot
writes from restoring those fields. Memory-store article saves and contribution
updates apply the same redaction. Full race tests pass on fresh database
`insider_deletion_attribution_20260930`; log
`/private/tmp/insider-deletion-attribution-race-20260930.log`. There is deliberately
no completion acknowledgement or HTTP receiver yet: subscriber/contact erasure,
queue erasure, session/access revocation and late-event handling remain necessary.
This is not a completed account deletion flow. The unshipped initial schema now
contains the deletion ledger; recreate local test databases when needed.

Deleted-account access checkpoint (September 30): existing account and linked
subscriber sessions check the durable deletion record before being used; OAuth
completion and new subscriber-link sessions reject deleted accounts. Lookup errors
deny access. Membership/article lookups also exclude deleted people, so late grant
records cannot restore access. Full race tests pass against fresh PostgreSQL
`insider_deleted_access_20260930`; log
`/private/tmp/insider-deleted-access-race-20260930.log`, plus targeted failure/recovery
session tests. This is functional access denial; comprehensive session/contact
payload erasure, the account-event receiver and completed acknowledgement remain
unfinished, as does remote queue erasure.

Deleted-account newsletter checkpoint (September 30): beginning deletion now
queues durable stop markers for linked subscribers in the same transaction as the
deletion record. Recipient selection excludes deleted accounts, and freezing a
stale selection after deletion also queues a marker. Subscriber locking makes a
freeze that finishes before deletion visible to its subsequent suppression scan.
Full race tests pass on fresh database `insider_deleted_newsletters_20260930`; log
`/private/tmp/insider-deleted-newsletters-race-20260930.log`. This stops newsletter
delivery; it does not erase stored contact/message content. Contact and remote
queue erasure, late identity/commerce-event handling and the authenticated receiver
with final completion acknowledgement remain unfinished.

Remote newsletter erasure checkpoint (September 30): deletion now atomically
queues independently acknowledged `/erasure` requests for frozen newsletter jobs,
including stale audiences frozen after deletion. The worker retries ambiguous
responses. Full race tests with fresh PostgreSQL and the actual mailer fixture
pass; log `/private/tmp/insider-deleted-mail-erasure-race-20260930.log`. The connected
test drops an erasure acknowledgement, restarts the mailer and replays the full
original message, then verifies one retained deduplication row with no message
content and one erasure marker. This proves active-queue logical erasure for
newsletter jobs, not provider mailboxes/logs/backups or local contact and receipt
content. Transactional-message erasure, local erasure and the authenticated
account-event receiver/final acknowledgement remain unfinished.

Account-owned transactional erasure checkpoint (September 30): receipts,
refund adjustments, editorial tests and confirmations with a known account now
persist immutable person ownership. Enqueue and deletion serialize per account;
new mail for deleted accounts is rejected. Existing messages receive durable stop
and erasure requests, are excluded from claims and are checked again before send.
Full race tests with fresh PostgreSQL and the actual mailer pass; log
`/private/tmp/insider-deleted-transactional-race-20260930.log`. The expanded connected
rehearsal verifies both newsletter and receipt content stay erased after restart
and stale replays (`/private/tmp/insider-deleted-transactional-connected-20260930.log`).
Anonymous confirmations created before account linking still need subscriber
ownership handling. Local contact/outbox erasure, late-commerce handling and the
account-event receiver/final acknowledgement remain incomplete. The unshipped
initial schema now includes transactional person ownership.

Pre-link confirmation erasure checkpoint (September 30): confirmations now store
immutable subscriber ownership independently of account ownership. Deletion finds
messages created anonymously before account linking; enqueue validates subscriber
ownership under its row lock, stale sends recheck the linked account, and deleted
subscribers/accounts cannot be relinked to resume delivery. Full race tests with
fresh PostgreSQL and the actual mailer pass; log
`/private/tmp/insider-deleted-anonymous-final-race-20260930.log`. The connected test
verifies newsletter, receipt and pre-link confirmation content all remain erased
after restart and stale replay. An unintended access-grant trigger edit caught by
the full suite was corrected before this passing run. Local contact/outbox erasure,
late-commerce handling and the authenticated deletion receiver/completion response
remain unfinished. Local databases require the current unshipped initial schema.

Local transactional outbox erasure checkpoint (September 30): account deletion
now clears recipient, subject, text, HTML, lease and retry-error fields from owned
transactional jobs while preserving deduplication/ownership and acceptance facts.
A guarded one-way `erased` transition requires a matching deletion record. Pending
and already accepted jobs are covered; stale workers and direct SQL resurrection
are rejected. Full race tests with fresh PostgreSQL and the actual mailer pass;
log `/private/tmp/insider-local-outbox-erasure-race-20260930.log`. This is logical
active-table erasure, not filesystem/WAL or backup erasure. Local subscriber/contact
records, frozen newsletter recipient/message snapshots, session payload removal,
late-commerce handling and final receiver acknowledgement remain incomplete.
The unshipped initial schema includes the erased outbox state.

Configure the shared commerce and mailer services, then rehearse the implemented membership lifecycle in beta before enabling recurring checkout. Confirm the editorial/event-benefit promise alongside that rollout.

| Area | Status | Remaining before production |
| --- | --- | --- |
| P0.1 RSS | Implemented | `/feed` now matches the existing 20-item mixed Substack contract and `/feed.xml` remains an alias. Rehearse imported-slug/GUID continuity, validate the production origin, then submit the separate podcast feed once to directories. |
| P0.2 access and series | Implemented | Verify policy language with editors. Server-redacted previews, an editor-selected override, public-interest acknowledgement, timed release, and opaque subscriber sessions are in place. |
| P0.3 preferences | Implemented | Rehearse double opt-in, stream changes, pause/unsubscribe, signed links, and migration provenance against beta. |
| P0.4 scheduling/outbox | Implemented foundation | “Send test,” separate publish/send times, repair, retry, and cancellation are in place; exercise crash/retry/cancel behavior in staging. |
| P0.5 mailer handoff | Implemented; real-queue tests pass | Deploy the mailer with provider identity/outcome capabilities, configure signed callbacks, then verify DKIM, unsubscribe headers and production-sized fanout. Insider polls results in the background and retains independent delivery facts. |
| P0.6 membership | Recurring checkout, status and cancellation implemented | Configure shared lifecycle delivery and rehearse Stripe renewals/cancellation and verified receipts in beta. Recurring checkout remains off by default. Card changes and plan switching need shared-commerce API support. |
| P0.7 Nostr signing | Exact Bunker approval and per-relay retry implemented | Configure the dedicated client and organization key, then rehearse public/protected scheduling, edit-and-resign, cancellation and signer-unavailable behavior in beta. |

### What to build next

1. Configure shared recurring checkout, the management endpoint and lifecycle receiver; rehearse signup, renewal, cancel-at-period-end, timeout/replay, receipt, expiry and refund before enabling the recurring flag.
2. Deploy the mailer with provider acceptance/outcome support and signed callbacks; rehearse signup, preferences, unsubscribe, fanout and background results with the central directory. Login now survives process restarts through Postgres.
3. Configure Bunker/relays and the optional X user token. Rehearse exact-event approval, partial relay retry and public-safe X announcements. Native X ambiguity requires operator review; its reconciliation UI remains future work.
4. Finish verified manual Bitcoin payout recording and merchant/tax accounting for closure refunds.
5. Leave Substack migration deferred. Richer topic feeds, per-story funnels and custom digests remain later product work.

Basic subscription controls are never a paid feature. Every subscriber can choose streams, use the supported `as published`/`weekly digest` modes, pause mail, or unsubscribe. A future paid experiment may compose a genuinely custom digest—such as chosen topics, day, and time—but it must not withhold consent, frequency, or safety controls from free subscribers.

### P0.1: general article RSS

- Preserve `/feed` as the canonical RSS 2.0 endpoint for public articles, posts, video announcements, and podcast episode pages; retain `/feed.xml` as an alias and keep `/podcast/feed.xml` as the enclosure feed submitted to podcast directories.
- Include complete content for public publications and only the server-generated preview plus canonical access link for protected publications. Never put a full member body or protected media URL in a public feed.
- Add `<link rel="alternate">` discovery, a visible feed link, stable GUIDs, canonical URLs, authors, tags, publication/update times, and cover images.
- Add `ETag`, `Last-Modified`, and conditional request handling. Add topic/series feeds and JSON Feed only after the canonical feed is stable.

### P0.2: access policy and series model

- Add stable series identifiers for `last-week-in-bitcoin`, `bitcoin-core`, `deep-dives`, `interviews`, `podcasts`, and `friday-show`, grouped in the UI as Briefings, Features, and Watch & Listen.
- Replace the binary public/member editorial choice with `public`, `subscriber`, and `member`, plus an optional `public_at` for member-first or subscriber-first releases.
- Let an email-only reader open subscriber-first content through an opaque signed mail link that creates a short-lived subscriber session; do not require a paid account or put an email address in the URL. This claim must never grant member access.
- Keep the safe 15% server-generated member preview and the editor-selected break override. Search, feeds, social payloads, and unauthenticated HTML receive only the authorized representation.
- Keep the editorial policy encoded in the editor: breaking/security reporting cannot be scheduled or published as permanently member-only without an explicit, persisted editor acknowledgement.
- Preserve one-time article entitlements alongside membership access.

### P0.3: Insider subscriber preference center

- Make Insider the system of record for contacts, six namespaced email streams, consent history, frequency, pauses, and notification preferences. Reuse existing bitcoin++ delivery contacts and global suppression where available without delegating stream ownership.
- Provide contextual signup: the stream associated with the signup surface is selected and disclosed, while unrelated streams remain optional.
- Give every subscriber a passwordless signed preference link with per-stream on/off controls, a global pause, unsubscribe from the current stream, and unsubscribe from all.
- Offer `as published` or `weekly digest` only where both make editorial sense. Fixed weekly products retain their named cadence. Custom day/time and quiet hours are a later experiment, not a launch dependency.
- Deduplicate a recipient targeted through multiple streams in the same campaign. Preserve `never selected`, `subscribed`, and `unsubscribed` as distinct consent states with timestamp and source.
- Do not automatically subscribe a member, ticket buyer, article purchaser, speaker, volunteer, or contributor to marketing email.

### P0.4: reliable publication and campaign scheduling

- Separate `publish_at` from `email_send_at`. Editors can publish without sending email, schedule email independently, select streams, preview, and send a test.
- Display and parse an explicit editorial timezone, persist UTC, and show the resolved timezone and instant before scheduling.
- Replace the process-local poller with a Postgres-backed transactional outbox and leased jobs before running multiple instances or sending production campaigns.
- Give Web, Email, Nostr, X, and podcast delivery independent states, idempotency keys, retry/backoff, cancellation, bounded errors, external IDs, and an audit trail.
- Recover safely if the process stops after making the web article visible but before enqueueing external delivery. A `published` article with an incomplete outbox must be repairable automatically.
- Treat mailer acceptance, provider send, delivery, bounce, and complaint as different states. Do not label webhook acceptance as final email delivery.

### P0.5: shared mailer handoff

- Resolve current Insider consent, frequency, and pause state at send time; combine it with the shared mailer's global suppression state and freeze an auditable, deduplicated recipient snapshot in Insider.
- Send an idempotent delivery request containing the authorized publication representation, subject/preview text, scheduled send time, and frozen recipient snapshot to the existing mailer. The mailer transports the campaign but does not reinterpret stream membership.
- Render recipient-specific email with an opaque open token and the recipient's authorized content. The generic public syndication webhook must continue to receive previews only.
- Extend the standalone mailer's job/result protocol to persist the btcpp job key and Mailgun provider message ID when the provider accepts a message. Authenticate and correlate later provider events by that identifier; the currently pinned mailer drops it, and recipient address plus approximate time is not a safe substitute.
- Send aggregate delivery, bounce, complaint, estimated-open, and click results back to the Insider campaign dashboard without exposing individual reader activity to writers.

### P0.6: launch the membership boundary

- Keep the weekly briefings, ordinary podcasts, Friday show, breaking news, and conference announcements open; use email delivery or a short release window as the free-subscriber benefit.
- Launch paid access only with a predictable promise: at least two substantive member publications per month plus bitcoin++ event benefits.
- Keep the implemented Insider-owned, append-only access-grant desk at `/studio/access`: it requires source, source reference, policy, actor, reason, dates, and one-way revocation evidence. It supports `commerce`, `manual`, `legacy_import`, `btcpp_benefit`, and `promotion` without fake purchases or receipts.
- Integrate automatic ticket presale/price-protection and workshop benefits as verified `btcpp_benefit` grants. A ticket may grant time-limited access but still must not imply email consent.
- Preserve current paid Substack terms as `legacy_import` paid-through grants, map founding supporters to the Patron tier, and leave the imported public archive open.
- Serve membership, billing, newsletters, notifications, and purchases at `/account` on Insider. Shared commerce remains responsible for provider verification and financial records.
- Give every settled membership payment, renewal, article unlock, public-release contribution, and future paid product an Insider Edition-branded transactional receipt email plus a printable `/account/receipts/{receipt_id}` page. Refunds receive linked adjustment receipts; policy grants never create fake receipts.
- Keep exact totals, tax, currency, payment reference, legal merchant, and paid-through/renewal terms visible beneath the branding. Lightning receipts show both sats settled and the order's fiat quote timestamp. Receipts bypass editorial opt-outs without changing newsletter consent and contain no marketing open tracker.
- Project only `none`/`free`/`paid` subscriber tier and `subscribed`/`not_subscribed` newsletter status to the private `btcpp.dev` dashboard, which deep-links to Insider.
- Let the bitcoin++ Insider organization issue separate free- and paid-subscriber badges. A person must independently accept or add a badge before it appears on `/whois`; the badge is never used for access control.

### P0.7: approve and sign Nostr events when scheduling

- Use the organization identity managed by `bunker.btcpp.dev`, provided its pubkey is the intended bitcoin++ Insider Nostr account. The organization `nsec` must never enter Insider, its database, environment, logs, or deployment host.
- Extend Bunker with a narrowly scoped NIP-46 `sign_event:30023` permission and a long-form-content validator. Accept only the expected NIP-23 tag shape, bounded Markdown, the managed identity's pubkey, and canonical bitcoin++ Insider origins; do not turn this into unrestricted organization-key signing.
- When an editor selects Nostr and schedules a publication, freeze the public-safe event, send that exact event to Bunker, display Bunker's authorization challenge, and require an authorized organization owner or manager to approve and unlock it. A selected Nostr delivery is not fully scheduled until the signed event is returned and durably stored.
- Treat the returned signature as the authorization grant for that one scheduled item, not as permission for Insider to sign other or revised content. The editor UI must show exactly what the grant covers and why another approval is required after any material change.
- Verify the returned event ID, signature, signing pubkey, kind, content, tags, and timestamp against the frozen request before accepting it. Store the signed event in the delivery payload and use its event ID as the destination external ID.
- Keep publication timing and relay delivery in Insider. At `publish_at`, the outbox worker sends the already signed event to configured public relays and records each relay acknowledgement, rejection, and timeout without asking Bunker to sign again.
- Any edit affecting content, access, slug, title, summary, topics, cover image, canonical URL, or publication timing invalidates the stored signature and requires a fresh Bunker approval. Removing the Nostr destination or canceling publication leaves the signed event unpublished.
- Continue applying server-side access redaction before signing: public work carries canonical Markdown, while protected work carries only the generated preview and canonical continuation link. Never sign the protected body into an event that will later be made public.
- Keep V1 approval exact and interactive. A revocable, policy-bound unattended publishing grant can be evaluated later, but it is not required for launch and must not weaken Bunker's existing two-factor protection by accident.
- Upgrade or patch the pinned `fiatjaf.com/nostr` serializer before making the Go race suite a release gate. Under the current Nix-shell Go 1.26 toolchain, `Event.Sign` trips `checkptr` inside the dependency's JSON string writer; ordinary unit and PostgreSQL integration suites pass without race instrumentation.

## V1.1: operational depth

- Postgres-backed OAuth sessions and scheduler leases
- Asset library and cleanup, image resizing, EXIF stripping, and stronger alt-text checks (direct Spaces uploads and Markdown insertion are implemented)
- Campaign experiments after the P0 mail path: resend to non-openers, editorial automations, and member-only custom digests
- Web-view counters with bot filtering and no cross-site identity
- Per-story funnel from recipient → estimated open → site visit → membership checkout
- Sitemap, structured article metadata, and search synonyms for common Bitcoin acronyms
- Tune the implemented 15% member preview with conversion data while preserving its server-side redaction and private-cache guarantees
- Tune the editor-selected preview break and 15% safe default with conversion and completion data

## V1.2 experiment: value-for-value article tips

The QR checkout, authenticated `btcpp.dev` OpenNode endpoints, article/author ledger, verified callbacks and reconciliation are implemented. Launch still requires deploying the companion service migration/routes and Insider checkout, then confirming a live payment as described in `btcpp-integration.md`.

- Detect native WebLN/Alby without prompting on load; request wallet permission and payment only from an explicit reader click.
- Offer 1K, 5K, 21K, and custom sat amounts; show the invoice QR immediately, with a `lightning:` wallet link and copyable BOLT11.
- Create a fresh amount-bound invoice for each attempt and mark it paid only after the authenticated bitcoin++ backend verifies settlement.
- Start with the existing OpenNode charge integration behind a provider interface, then add a direct Core Lightning adapter. Evaluate `zap-tunnel` only as an optional LNURL edge after confirming maintained CLN support.
- Attribute tips to the publication and its trusted bitcoin++ person IDs. Define the treasury/author split and withdrawal policy before representing a tip as a direct author payout.
- Add aggregate sats, payer conversion, provider failure, and settlement-latency metrics without exposing individual reader payment activity to writers.
- Explore LNURL-pay or BOLT12 reusable entry points and NIP-57 zap requests/receipts after verified author Lightning/Nostr profile fields exist.

## V1.3 experiment: pay per article

Trial one-time purchases on a small, editor-selected set of member articles. Membership remains the best-value default; pay-per-article gives occasional readers another way to unlock a story without starting a recurring subscription.

The server-rendered 15% preview, fixed $2.10 launch price, shared-commerce checkout request, authenticated fulfillment receiver, and local commerce-backed article grant are implemented. Current OAuth entitlement consumption remains as transitional compatibility. Launch still depends on the companion bitcoin++ checkout/provider worker, settlement dispatcher, receipts, and production secrets.

- Let editors opt an article into the experiment at the fixed $2.10 launch price; never apply a price retroactively to an article that was public. A later price change requires a versioned policy and must not alter settled orders.
- Require bitcoin++ sign-in before checkout so the purchase follows the reader across devices without creating a second identity system.
- Initiate Stripe one-time Checkout Sessions and OpenNode charges from the Insider interface through shared commerce; grant access only after an authenticated fulfillment event backed by verified settlement.
- Store the durable article grant in Insider, keyed by bitcoin++ person ID and publication ID and linked to the immutable shared-commerce order item. Keep provider payment, price/currency, receipt, and refund evidence in shared commerce.
- Authorize a gated article when the reader has either an active Insider membership or an unrevoked entitlement for that article.
- Show purchased articles and receipts in the Insider dashboard. A one-time article purchase must not imply newsletter consent or automatically issue or accept an Insider-organization subscriber badge.
- Keep the article preview, price, membership alternative, refund terms, and expected access duration clear before checkout.
- Measure preview → checkout → purchase conversion, membership conversion, refunds, and whether one-time sales cannibalize or lead to memberships. Review the experiment before enabling it publication-wide.

### Gift reads

Gift-read bundles are implemented locally alongside pay-per-article: **Share this
article** offers 5, 10, 25, or custom recipient reads, optional buyer access, a
reusable link, account inventory, and top-ups. Explicit account-bound claims use
one credit per new reader; previews and existing access use none. Eligible bundle
payments count toward public opening. The same one-time checkout tax-integration
gate remains in force. See [gift reads](gift-reads.md) for the commerce contract and
verification coverage.

## V1.4 experiment: fund public access

Let readers collectively fund the permanent public release of an eligible member article. Start with an editor-selected pilot. Set each release price to the maximum of 10 annual memberships, 1,000 individual unlocks at the fixed $2.10 launch price, or the documented production cost plus 25%. Every eligible article therefore has a $2,100 floor; shorter pieces can remain ineligible or be made free by editorial policy, while unusually costly research may require more.

- Freeze the eligibility, price, currency, and article identity before checkout. Quote the current sat equivalent for Lightning rather than hard-coding a volatile sat amount.
- Fulfill only from an authenticated, idempotent shared-commerce event backed by verified settlement. Atomically record the Insider funding event and make the full canonical article public.
- Ask the funder to confirm the exact public bitcoin++ identity shown at checkout. Never derive public attribution from a Stripe/OpenNode billing name or email address.
- Snapshot the funder's stable person ID, public ID, display name, and `/whois` URL. Keep the immutable commerce order-item reference and financial evidence in shared commerce.
- Centralize access presentation: one public contributor renders as `Open access · Funded by <name>`, one private contributor as `Open access · Funded by a reader`, and a collective release as `Open access · Funded by N readers`. The article page lists every opted-in identity. Any future syndicated access label must use the same credited presentation.
- Make clear that payment buys public access only: no editorial influence, copy approval, logo, promotional link, author credit, or automatic Insider-organization badge.
- Never silently re-lock a public URL after a refund or reversal. Preserve the funding event and handle the financial exception through the audited commerce workflow.
- Measure offer views, checkout starts, settled releases, funder-to-member conversion, newly public readership, and downstream membership conversion before expanding the pilot.

## V2: article comments

Add reader discussion after the core launch, focused on corrections, questions, and conversations with reporters.

- Require bitcoin++ login to post comments and replies.
- Apply the article's access rules to reading and posting comments, including comments on paid articles.
- Support comments and one level of replies, with clear labels for reporters, contributors, and the article's authors.
- Include reader reporting, moderator deletion, and an editorial control to close comments on an article.
- Assign responsibility for moderation and encourage authors to participate before enabling comments.
- Defer likes, rankings, and comment notifications beyond the initial version.
- Consider Nostr replies in a later phase, with clear attribution and moderation before displaying external replies.

## V2: author revenue sharing

Lightning tips now have an agreed default: a 20% pool of gross tips before fees, split equally among the authors. Admin-only default settings, editor overrides per piece and author, invoice snapshots, verified author accruals and private earnings statements are implemented locally. Deploy Insider migration 023 and bitcoin++ migrations 194–195 together with the new routes. Accounts classification, payment-health API coverage and actual withdrawals still need integration.

Author shares for one-time reader unlocks and reader-funded public releases remain `XX%` until a separate policy is adopted. Membership revenue remains outside this calculation unless a later policy explicitly allocates it.

- Publish the author-share percentage and calculation basis before accepting a payment. Define explicitly whether the share applies to gross revenue or net revenue after payment fees, refunds, chargebacks, and taxes.
- Snapshot the applicable policy version, percentage, article, authors, and split when the order is created. Later policy changes must not rewrite earlier earnings.
- Default coauthored work to an equal split. Editors may set a different tip split for a piece; authors cannot change their own rates. A byline change after payment must not silently redirect accrued earnings.
- Record append-only accrual, adjustment, refund, and payout entries linked to the immutable shared-commerce order item or verified Lightning settlement. Never infer earnings from aggregate analytics.
- Show each author a private statement with source article, revenue type, gross amount, deductions, share calculation, accrued balance, payout, and adjustment history.
- Let authors record a private, prospective earnings instruction inside Insider. The initial pilot supports retaining the eligible balance or directing 100% of future article earnings to OpenSats; add partial allocations and more recipients only after the ledger and operations are proven.
- Store preference changes append-only and snapshot the active preference on every accrual. A later change must never redirect past compensation. bitcoin++ verifies the charity/payee record and performs disbursement; Insider stores no charity banking or tax credentials.
- Do not represent author-directed giving as bypassing payee reporting, automatically reducing taxable compensation, or guaranteeing a personal charitable deduction. Final accounting and tax treatment must follow the adopted legal structure and jurisdiction.
- Pay only to an author-controlled destination verified through their bitcoin++ identity. Support Lightning first where operationally appropriate, with payout thresholds, cadence, failed-payment recovery, and destination-change safeguards.
- Let revenue accrue before an author is payout-ready, but keep every withdrawal locked until `btcpp.dev` returns a current `eligible` payee-compliance status. bitcoin++ owns collection and review of the applicable W-9, W-8 series form, or jurisdictional equivalent, plus any required year-end 1099 or equivalent reporting.
- Keep tax forms, taxpayer identifiers, legal names, addresses, withholding details, and compliance evidence out of Insider's database, logs, and OAuth claims. Insider receives only the person ID, opaque eligibility status/version, check time, and a bitcoin++ URL where the author can resolve missing requirements.
- Recheck eligibility server to server when a payout is created; a stale cached status must never release funds. Missing, pending, blocked, or expired documentation leaves the balance accrued and visible but not withdrawable.
- Establish withholding, sanctions, currency-conversion, abandoned-balance, and minimum-payout policy before enabling withdrawals. Do not describe checkout funds as paid directly to an author when they are actually collected and settled by bitcoin++ first.
- Keep public-release attribution independent from revenue sharing: the funder receives the public credit, while author earnings remain private financial information.
- Decide whether editors, photographers, illustrators, producers, and other credited contributors participate before expanding beyond author-only splits.

## V2: cryptographic authorship

- Let authors register and prove control of an OpenPGP signing key through their bitcoin++ profile; publish fingerprints and preserve revoked or rotated keys for historical verification.
- Sign the exact UTF-8 bytes served by each article's canonical Markdown source and publish an ASCII-armored detached `.asc` signature beside the `.md` artifact.
- Support multiple signatures for coauthored work and record the signing time, signer fingerprint, and immutable Markdown SHA-256 in the publication record.
- Keep private signing keys outside the Insider web process. Use an isolated signing service or hardware-backed operator workflow, and never claim an article is signed until verification succeeds.
- Add a reader-facing verification view and document command-line verification without making PGP a prerequisite for reading or syndication.

## V2: Nostr-native notes and live streams

Expand beyond V1's NIP-23 article syndication so Insider can originate native Nostr formats from the same editorial desk. Nostr remains a distribution and conversation network; Insider remains the canonical archive, access-policy authority, and analytics source.

- Add distinct Studio workflows for **Nostr note** and **Live stream** alongside articles. Notes support drafts and scheduled publication; live streams support scheduled announcements plus explicit `Go live` and `End stream` controls, each with a preview of the exact event that will be signed.
- Publish short notes as NIP-01 kind `1` events, with an editor-visible preview of the exact text, links, mentions, media tags, and reply/quote context before signing. A note can announce an Insider publication or stand on its own.
- Publish livestream metadata as NIP-53 addressable live-activity events (kind `30311`), including the stable event identifier, title, summary, image, host/participant identities, start time, streaming URL, hashtags, relay hints, and explicit `planned` → `live` → `ended` lifecycle updates.
- Treat Nostr as the discovery and metadata layer, not the video host. Send the actual media to the configured streaming origin/CDN, then publish only the appropriate playback URL and canonical Insider event page to relays.
- Make access unambiguous before scheduling. A public stream may expose its public playback URL; a subscriber/member stream publishes only public-safe metadata and the canonical Insider access page—never a reusable protected playback URL or token.
- Reuse the transactional publication outbox, idempotency keys, retries, cancellation, and per-relay receipts. Notes and every live-activity lifecycle update are independent, auditable delivery items rather than hidden side effects of saving a draft.
- Extend Bunker with separate, narrowly validated policies for kinds `1` and `30311`. Sign the initial note or planned live item at scheduling time. Because a live activity needs later state changes, either require exact approval for every update or introduce a revocable, time-bounded grant restricted to one event identifier, allowed fields, relays, and session window; never reuse an unrestricted organization signing grant.
- Optionally surface the live event's Nostr conversation on its Insider page in a later moderation phase. Keep relay selection, spam controls, report/block handling, author labels, and whether NIP-53 live-chat events are retained as explicit product decisions rather than silently importing every reply.
- Preserve a durable post-stream record: mark the activity ended, link the recording/transcript when available, and connect the Nostr event, Insider archive page, podcast/video publication, and analytics without changing their stable identifiers.

## V2: broader social video

- LinkedIn article/link announcements if an approved organization integration is available
- Instagram/Reels delivery for explicitly selected short videos, including aspect-ratio/caption validation
- YouTube Shorts reuse through the existing YouTube integration
- Platform-specific preview and approval instead of blindly duplicating one caption everywhere

X delivery supports a per-publication choice of link post or native Article through
the official draft/publish endpoints. Native Articles preserve public formatting
and the protected preview boundary with a canonical continuation link. Draft IDs
and requests are persisted across retries; ambiguous responses require review.
Native cover uploads are supported, including replacements after saved edits.
Inline image uploads and corrections to published X Articles remain follow-up
work. Insider remains the canonical publishing destination.

## V2: Shorts editor

- Turn an existing Insider video or recorded podcast into short clips without changing the original recording.
- Select in/out points on a timeline, with transcript-based selection and editable captions.
- Reframe to vertical 9:16, adjust the crop or speaker focus, and preview mobile-safe text placement.
- Add Insider branding, a title or opening hook, and optional caption styling.
- Save multiple clip drafts linked to the source publication; render in background jobs with progress and retry support.
- Export MP4 or publish approved clips through Insider's separate YouTube channel; apply the current Shorts format and duration rules at export time.
- Keep reporter ownership and contributor assignment rules: contributors can prepare assigned clips, while the owning reporter or an editor approves scheduling and publication.

## Analytics principles

- Label email opens as estimates.
- Keep raw events for a short documented retention period; retain aggregates longer.
- Do not put emails or person IDs in tracking URLs.
- Never expose individual-reader activity to writers; editors see aggregate publication and campaign results.
- Record platform delivery IDs and timestamps, but link out to platform-native analytics rather than scraping private interfaces.

Account-event receiver checkpoint (September 30):
`POST /api/internal/account-events` now accepts the shared bitcoin++ deletion
contract with a dedicated `INSIDER_ACCOUNT_EVENTS_TOKEN` (minimum 32 characters).
Configure the same token on bitcoin++ and set its
`INSIDER_ACCOUNT_EVENTS_ENDPOINT` to this route. The request requires JSON schema
version 1, `event_id=account-deleted:{person_id}`, and the matching Idempotency-Key.
Malformed/unauthenticated requests cannot create deletion records. Valid requests
run the replayable local cleanup and wake remote mailer erasure processing.

The response is **202 pending** until local cleanup and all owned-message erasure
acknowledgements are complete, then **204**. bitcoin++ retains/retries its event on
any other status. Local cleanup failure returns 503. The receiving process also
sweeps its sessions before completion; other processes enforce deleted-account
access denial and run their independent session sweeps. The following audit
checkpoints describe coverage and remaining operational verification:

- Legacy import email erasure is now implemented: deletion clears the address
  for linked pending/resolved/expired imports while preserving the remaining
  audit fields. The guard rejects new imports for deleted identities, restoration
  and later resolution. The full fresh-PostgreSQL race suite and mailer fixture
  pass (`/private/tmp/insider-legacy-erasure-race-20260930.log`).
- Receipt buyer email erasure is implemented. Deletion clears only the local
  contact field; late receipts are stored without email, identical financial
  replays succeed, and conflicting payment facts remain rejected. Receipt/refund
  email enqueue skips deleted accounts so late commerce projections can finish.
  The full fresh-PostgreSQL race suite and real queue-only mailer fixture pass
  (`/private/tmp/insider-receipt-erasure-race-20260930.log`). Shared commerce
  remains the financial authority; no central financial records were changed.
- Original contribution profile snapshots are now redacted too. Names and
  payment facts remain; identical/late events cannot restore public IDs or profile
  links. Changed names/amounts remain conflicts. Contribution writes serialize
  with deletion, using consistent campaign/publication lock order. The full
  fresh-PostgreSQL race suite with the queue-only mailer fixture passes
  (`/private/tmp/insider-contributor-erasure-race-20260930.log`).
- Session cleanup now checks each replica's inactive sessions on an independent
  30-second timer, and the deletion receiver immediately sweeps its own replica.
  It removes deleted/expired profiles and tokens without requiring a browser
  request; database failures retain live sessions while access remains denied.
  Session creation checks deletion before and after insertion, and confirmation
  sessions now retain subscriber ownership. Full race tests with fresh PostgreSQL
  and the mailer fixture pass, including two-replica cleanup and login/deletion
  crossing (`/private/tmp/insider-session-erasure-verified-race-20260930.log`).
  This is eventual per-replica cleanup, not proof that every deployed replica has
  already swept; completion/operational verification still needs that distinction.
- Signed newsletter links now honor deletion: preferences and one-click
  unsubscribe return gone; article links cannot create sessions. Open events carry
  the existing opaque recipient hash. Deletion removes matching activity and
  retains hash tombstones, serializing with new opens so old pixels cannot restore
  it. The GIF response is unchanged. Fresh-PostgreSQL/full race tests, concurrent
  open/deletion, unrelated-reader preservation and the mailer fixture pass
  (`/private/tmp/insider-deleted-links-verified-race-20260930.log`). Remaining
  commerce paths still need the final end-to-end completion audit.
- Completion must wait for every required mailer erasure acknowledgement and
  successful local cleanup; a suppression acknowledgement alone is insufficient.

These are implementation findings, not a decision to retain these fields forever.
Provider logs, mailboxes and backups are outside the local active-queue rehearsal.

Deletion recovery checkpoint (September 30): local cleanup now has a durable
`local_cleaned_at` marker, retry availability and attempt count. An independent
30-second worker retries interrupted jobs in bounded batches with backoff; it does
not depend on bitcoin++ redelivery or publication success. Repeated work is
idempotent and serialized per person, and stale failures cannot revive cleaned
jobs. Success wakes remote mailer processing but never marks overall deletion
complete.

The full race suite passes on fresh PostgreSQL with the queue-only mailer fixture
(`/private/tmp/insider-deletion-recovery-race-20260930.log`). A database fault
interrupts the post-commit payload pass; the test verifies pending intent, retry
backoff, recovery through a newly opened store/server, and retained remote erasure
obligations. Final acknowledgement still needs complete local/remote and deployed
replica evidence; the receiver continues returning 202 pending.

Deletion completion checkpoint (September 30): the receiver now persists completion
and returns 204 only after local cleanup and all required remote erasures are
acknowledged. Required jobs are derived from newsletter/transactional ownership:
missing markers and suppression-only acknowledgement block completion. Replay is
idempotent and retains the original completion timestamp. No-message accounts can
complete after local cleanup and the receiving process's session sweep.

The full race suite passes on fresh PostgreSQL with the real queue-only mailer
fixture (`/private/tmp/insider-deletion-completion-verified-race-20260930.log`). Tests
cover pending/204 replays, missing markers, unfinished local cleanup, and the real
mailer's lost erasure acknowledgement followed by restart/retry and safe stale
message replay. This verifies local active-store/queue completion; deployed
bitcoin++ handoff, replica scheduling, provider logs/mailboxes and backup policy
remain separate operational gates.
