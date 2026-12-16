# Membership, login, email and social integrations

Deployed to `https://beta.btcpp.dev` on November 16, 2026. The beta connects to
bitcoin++ OAuth, the central email directory, shared membership management, and
the shared mailer through an encrypted SSH tunnel. The existing "btc++ insider
edition" Bunker identity has authorized its dedicated NIP-46 client.

The merchant confirmed `btcplusplus LLC` and publication tax code
`txcd_10503002` for recurring memberships. This is Stripe's downloadable
news/newsletter subscription category; Alerts uses its separate SaaS category.
Both products use the existing shared Stripe account. Native X needs an OAuth
user token. Substack migration is deferred.

Recurring card memberships are enabled on beta. Deployment probes confirmed
both monthly and annual requests pass configuration and term validation, then
reject nonexistent buyers before contacting Stripe. These probes do not verify
a completed payment or renewal.

## Paid membership

`/account` supports explicitly consented recurring Stripe checkout at $21/month
or $210/year plus applicable tax.
The shared commerce service supplies the current recurring agreement, billing
period, and cancel-at-period-end status. Cancellation keeps its original request
ID and reviewed revision across pending responses or timeouts. Only a confirmed
commerce response is presented as success. Checkout redirects and billing-state
observations never grant reading access; verified settlements do.

Configure on Insider:

- `BTCPP_COMMERCE_CHECKOUT_ENDPOINT=https://btcpp.dev/api/internal/insider/checkouts`
- `BTCPP_COMMERCE_MANAGEMENT_ENDPOINT=https://btcpp.dev/api/internal/insider/subscriptions`
- `BTCPP_COMMERCE_TOKEN`, matching the shared service credential
- `INSIDER_COMMERCE_FULFILLMENT_TOKEN`, a separate inbound credential
- `INSIDER_RECURRING_MEMBERSHIP_ENABLED=true` only after staging verification
- `INSIDER_LEGACY_CHECKOUT_DISABLED=true` on beta

On shared commerce, set `INSIDER_MERCHANT_NAME=btcplusplus LLC` and
`INSIDER_STRIPE_TAX_CODE=txcd_10503002`. The merchant approved this exact category
from the [Stripe tax-code reference](https://docs.stripe.com/tax/tax-codes).

The older fixed-term card/Lightning, individual-article, and public-access
checkout adapters do not yet integrate shared tax quotes. The beta blocks those
routes and omits their purchase controls while retaining tax-aware recurring
checkout. Complete their tax calculation and settlement integration before
removing the legacy checkout gate. Existing receipts and fulfillment remain
available.

[Gift-read bundles](gift-reads.md) use the same one-time checkout gate. Their
companion product is `insider.article.gifts`; quantity, link identity, and optional
buyer access are carried through verified settlement and refund delivery.

The NixOS module supplies the two endpoints. The recurring flag defaults to false;
existing recurring customers can still view status and cancel with the management
connection configured when new recurring checkout is disabled.

On shared commerce, configure `INSIDER_LIFECYCLE_ENDPOINT` to
`https://beta.btcpp.dev/api/internal/commerce/subscription-state` during beta, and
use the matching fulfillment token. Keep the existing settlement endpoint at
`/api/internal/commerce/open-access`. Lifecycle revisions are ordered and replay
safe; cancellation confirmation email is committed to the transactional outbox
with the event. Account deletion erases the lifecycle email address and suppresses
later lifecycle mail. Receipt totals include tax while membership grants validate
the underlying product price.

Changing plans, updating a saved card, and a hosted billing portal are not provided
by this management API. These require additional shared-commerce endpoints.

### Billing address and tax authority

Stripe Checkout requires a billing address and enables automatic tax. The
completed Checkout Session exposes the collected postal code at
`customer_details.address.postal_code`, alongside its country and state. Insider
does not submit a signup/profile postal code to this checkout. Shared commerce
retrieves authenticated Stripe invoices, requires completed automatic tax, and
records Stripe's invoice tax amounts. A profile ZIP must not replace this billing
address or be used to recalculate a settled invoice's taxes.

Stripe retains the billing address. Insider's receipt projection contains the
resulting tax amount and provider references, without copying the postal code
into the reader's profile.
Use the relevant invoice's address snapshot for historical billing evidence,
and Stripe's current billing details for future renewals. Do not treat the first
checkout's ZIP as permanently current. Stripe-collected addresses are still
customer-provided; issuer address verification is a separate check and is not
proof of residence. See [Checkout tax address selection](https://docs.stripe.com/tax/checkout/page)
and [card address verification](https://docs.stripe.com/disputes/prevention/verification).

## Login

With `INSIDER_DATABASE_URL`, OAuth PKCE attempts and sessions persist in Postgres
across deploys and server instances. OAuth attempts are consumed once. Session
cookie tokens are stored as hashes; OAuth access/refresh tokens are encrypted
using a key derived from the stable `SESSION_SECRET` and bound to the individual
session, provider, client, and account.
Logout revokes the shared record, and account deletion removes linked sessions.
OAuth sign-ins last up to 30 days. Insider verifies current identity and roles
every 15 minutes on use and renews expired access tokens without interrupting
editing. Concurrent requests share a database lock during renewal. Revocation
ends access on the next verification; temporary provider failures deny stale
authenticated access while preserving recoverable credentials. Email-link and
demo sessions remain one hour; OAuth attempts expire after ten minutes.
An unavailable login attempt now leads to a clean restart page with a “Sign in
again” action. Reloading a completed callback keeps an existing signed-in session.
Callbacks match their browser state before consuming the saved attempt, so an
older tab cannot discard a newer login. Login redirects and callbacks are not
cached and do not send their URLs as referrers.

Register the correct `/auth/callback` origin with bitcoin++ and configure
`BTCPP_OAUTH_CLIENT_ID` and `BTCPP_OAUTH_CLIENT_SECRET`. The client must allow
`identity:self:read`, `profile:self:read`, and `offline_access`; add the last scope
to existing registrations before deploying migration `021`. The next sign-in
requests that additional consent once. Existing sessions keep their original
expiry. Demo mode remains local
only. Memory storage is also local only.

## Email

Configure `MAILER_ENDPOINT`, `MAILER_SECRET`, `MAILER_FROM`, and `MAILER_DOMAIN`,
plus `EMAIL_DIRECTORY_TOKEN` for central signup and consent. See
[email-directory.md](email-directory.md) for directory setup.

The deployed standalone mailer must expose `provider_acceptance_status` and
`provider_delivery_outcomes` through its authenticated `/capabilities` endpoint.
Local connected tests used mailer commit `8196723` from
`codex/mailer-master-release`. An older mailer that drops provider message IDs
cannot provide delivery evidence. Configure signed Mailgun callbacks on the mailer,
including its signing key and sending-domain allowlist; callbacks do not go to
Insider. Verify DKIM, sender identity and unsubscribe headers in staging.

Insider now polls results without someone opening Studio: every five minutes for
recent campaigns, then daily after 30 days. Results are requested by frozen job
key in batches of 100 and retained durably. Acceptance, delivery, bounce and
complaint remain independent facts across late callbacks, restarts and erasure.
Provider acceptance does not count as delivery. Estimated opens remain separate.

## Nostr and X

Configure `NOSTR_BUNKER_URI`, `NOSTR_CLIENT_SECRET`, `NOSTR_PUBLISHER_PUBKEY` and
`NOSTR_RELAYS` together. Editors approve the exact public-safe NIP-23 event through
Bunker before scheduling. Retries reuse that signed event and contact only relays
that have not accepted it. Partial relay acceptance stays retryable.

Protected Nostr articles end at the editor-selected preview break (or the default
15% cutoff), followed by a **Read the full article on bitcoin++ Insider Edition**
link to the canonical article. The link is part of the exact event approved in
Bunker; previously signed protected drafts need approval again when this copy
changes. Public articles keep their complete body.

For native X posts and Articles, configure `INSIDER_X_CLIENT_ID`,
`INSIDER_X_CLIENT_SECRET`, `INSIDER_X_USERNAME=btcinsider__`, and an independent
32+ character `INSIDER_X_TOKEN_KEY`. Use X's **Web app, automated app or bot**
OAuth 2.0 client type and register `https://beta.btcpp.dev/auth/x/callback`.
The Developer Console's app-only Bearer Token and Consumer Key cannot authorize
this publishing connection.

An editor opens `/studio/x` and selects **Connect X**. The authorization requests
`tweet.read`, `tweet.write`, `users.read`, `offline.access`, and `media`, uses PKCE and a
single-use callback bound to the initiating editor, and verifies the returned
username against the configured account. Access and refresh tokens are encrypted
in PostgreSQL, bound to the client and X user ID. Keep the encryption key across
deployments. Refreshes persist rotated credentials while holding a database row
lock, so multiple workers cannot spend the same refresh token concurrently.

Connecting leaves publishing paused. **Check connection** verifies account access
without publishing; it does not prove Article entitlement. **Enable X publishing**
allows scheduled and waiting X deliveries to run, so review outstanding deliveries
before enabling it. An uncertain refresh response or rejected credentials requires
reconnection. Disconnecting removes Insider's saved tokens, not existing X posts
or the authorization in X's account settings.

Connections made before cover uploads were added need **Reconnect** to grant
`media`, then **Enable X publishing** again. Existing text-only credentials can
still refresh; the media permission is never added silently during a refresh.

The legacy `X_USER_ACCESS_TOKEN` setting remains supported without automatic
refresh. When OAuth settings are configured, their connection takes precedence
over the static token and webhook, including when disconnected or paused.

In Studio's **Settings & publishing → Distribution**, select X and choose its
format: **Link post** or **Native Article**. Existing publications default to link
posts. The editorial API and portable editorial Markdown expose `x_format`
(`post` or `article`; empty retains the legacy post format). The format is locked
with the distribution settings once the website story is published.

Link posts use the [create-post endpoint](https://docs.x.com/x-api/posts/create-post),
`POST https://api.x.com/2/tweets`, sending a bounded headline and canonical URL.
Native Articles use the official [Articles API](https://docs.x.com/x-api/articles/introduction):
`POST /2/articles/draft` followed by `POST /2/articles/{article_id}/publish`.
The X account must be [eligible to publish Articles](https://help.x.com/en/using-x/articles).
Both formats use the existing X delivery schedule and editorial permissions.

Native Articles include the title, subtitle, and public body, or only the protected
preview with its canonical continuation link. Formatting is converted into X's
DraftJS blocks: headings, lists, quotes, emphasis, links, code, and tables.
The saved cover is uploaded through `POST /2/media/upload` and attached as
`cover_media` when creating the draft. Cover sources use the existing bounded,
public-address image loader; local uploads are read directly. Images are cropped
to the X Article header's 5:2 frame, resized to at most 2000×800, flattened onto
white, and converted to JPEG under X's 5 MB limit. The official bitcoin++ Insider
Edition logo is composited inside the finished header's bottom-right corner,
with a 3%-of-width inset and slight transparency, without a shadow.
This treatment is shared with the Nostr article header;
the original website artwork is retained. The cover design version participates in preview
matching so a watermark update replaces existing scheduled drafts.
In **Artwork & media → Social header crop**, choose Center or keep the bottom, top,
left, or right of the image. The preview updates immediately; saving replaces a
scheduled X draft. `x_cover_position` is also available in the editorial API,
templates, and editorial Markdown. The setting changes both X and Nostr headers.
Changing it requires a new Nostr approval while preserving the scheduled time.
Before contacting Bunker, Insider renders and stores the JPEG at a stable public
`/article-headers/<source-digest>.jpg` URL, which becomes the NIP-23 `image` tag.
The stored bytes never change or depend on the source remaining available.
Failed image preparation fails the signing request; it cannot approve a missing
header. Existing published events with their original cover URL can still retry
relay delivery. Deploying this treatment puts scheduled Nostr articles with
covers on hold until their new image URL is approved.
A missing or rejected selected cover fails the draft with a visible retry/reconnect
message instead of silently omitting artwork.
Changing the cover URL replaces a scheduled X draft, just like changing its text.
The saved source URL participates in preview matching and frozen delivery retries;
uploaded media IDs are only added to the outgoing X request. Inline images and
primary audio/video media remain links.
The canonical continuation link is also included for public articles. No protected
body or media is uploaded. Native delivery takes precedence over `PUBLISH_WEBHOOK_URL`;
Articles require the user token and never silently fall back to link posts.

Every X attempt is persisted before sending. Confirmed posts retain their external
ID. An ambiguous timeout, server error or interrupted send becomes `needs_review`
and is not automatically reposted. Inspect the publication account before deciding
how to reconcile it; an operator reconciliation UI is not implemented. The legacy
Article drafts retain their exact request and returned draft ID before publication.
Retries after explicit rejections reuse that draft; a crash after the draft ID was
saved can resume publication. An ambiguous draft or publish response also requires
review. Cancellation is checked again between creating and publishing the draft;
a canceled draft can remain unpublished in X. Corrections to already published
Articles must be made on X; Insider does not republish them automatically.

The legacy X webhook remains available for link-post delivery and must return a
nonempty `external_id` on success.
For protected articles, its `publication.markdown` and `publication.html` fields
include the same continuation link immediately after the preview. Adapters should
preserve it when publishing the preview as article content.

## YouTube

Direct publishing support is implemented for [bitcoin++ Insider Edition](https://www.youtube.com/@btc_insider).
Its permanent channel ID is `UCF4YS7LRclskSykUg8AwowA`, verified against the
channel's canonical URL and metadata on November 16, 2026 and pinned in the beta
NixOS configuration and environment examples. Google OAuth credentials and the
token encryption key are installed on beta and verified in the running service;
their local source is the ignored `.env`. The beta callback is registered in the
downloaded client configuration. Authorizing the channel through Studio is still
pending. This connection does not reuse the main bitcoin++ channel token.

1. Enable YouTube Data API v3 in the Google project and create a web OAuth client.
   Register the exact `BASE_URL/auth/youtube/callback` redirect, which is
   `https://beta.btcpp.dev/auth/youtube/callback` for beta.
2. Keep `INSIDER_YOUTUBE_CHANNEL_ID=UCF4YS7LRclskSykUg8AwowA` and configure
   `INSIDER_YOUTUBE_CLIENT_ID`, `INSIDER_YOUTUBE_CLIENT_SECRET`, and
   `INSIDER_YOUTUBE_TOKEN_KEY` together. The channel ID alone leaves authorization
   and delivery disabled. The encryption key must be an independent
   random secret of at least 32 characters and retained across deployments.
   The deployment environment allowlist includes all four variables.
3. An Insider editor opens `/studio/youtube` and authorizes the Insider channel.
   Authorization uses PKCE, a single-use state bound to that editor, offline
   access, and YouTube upload/read/update scopes. Google must return the exact
   configured channel ID before any connection is saved. Configure the Google
   consent screen and eligible users for the intended release environment.
4. Attach an original video to a public Video post and select YouTube. Publishing
   or scheduling uses existing permissions: reporters publish their own posts,
   editors any post, contributors prepare assigned posts for review.

Uploads start after the canonical story publishes, so a scheduled story's video
may become public later while it uploads and processes. Only public videos are
eligible; embedded YouTube links and audio-only podcast files are not upload
sources. Title, description, source file and target channel are frozen per job.
The description links to the canonical Insider story.

Migration `007` stores the encrypted refresh token and durable upload records.
The token is encrypted with AES-GCM and bound to the channel ID. Disconnecting
removes Insider's stored connection, without revoking other apps' Google access.
Losing or rotating the encryption key requires reconnecting the channel.

The publisher saves Google's resumable session before sending video bytes,
checks its acknowledged offset after interruptions, and retains the video ID
through processing. Uploads start private and become public only after processing
and another channel check. Delivery succeeds only when Google reports public
visibility. Normal upload/processing polls do not consume the failure retry
budget. Expired sessions, changed source files, processing failures, and videos
that remain private after publication require review; they never trigger an
automatic replacement upload. Canceling stops subsequent queued work; it does
not delete a video already present on YouTube.

External source media must support byte ranges and stable strong ETags (the
Insider Spaces media store does). Local development media uses size and file
modification time. Source downloads reject private-network destinations, and
upload tokens are sent only to Google's API origin. The application uses the
[Google resumable upload protocol](https://developers.google.com/youtube/data/guides/using_resumable_upload_protocol)
and [web server OAuth flow](https://developers.google.com/identity/protocols/oauth2/web-server).

## Podcasts

The podcast publishing workflow now has a Studio desk, persistent show settings,
MP3/M4A uploads, episode metadata, a compatible JPEG cover, and feed hosting checks.
See [podcast publishing](podcasts.md) for setup and directory submission. This
checkpoint is local; directory submission and real playback verification remain.

## Verification

The local YouTube suite passes with PostgreSQL and the race detector. It covers
channel mismatch, OAuth replay and role checks, encrypted credentials, resumable
chunks across publisher restarts, lost final-upload responses, prolonged
processing, expired sessions, restricted visibility, source changes, cancellation,
and stale leases. Mobile and desktop browser checks cover channel settings and
saving the YouTube destination. The isolated Nix release build passes. These
checks use a fake Google API; no real video has been uploaded or published.

The Go race suite passed with disposable PostgreSQL and the real queue-only
mailer fixture. Coverage includes cross-instance login/logout, OAuth replay,
ordered billing revisions and deletion, taxed membership receipts, provider
callbacks before acceptance, restart recovery, duplicate complaints, erasure,
background report claims, partial Nostr relay retries and ambiguous X sends.
Browser checks exercised consent, pending/confirmed cancellation, and account
layout on desktop and mobile with synthetic local accounts. No real payments,
emails, Nostr events or X posts were made.

Deployment checks verified public HTTPS health, the registered OAuth callback and
login redirect, authenticated directory and membership lookups, mailer
capabilities through the beta tunnel, and the approved Bunker connection's
organization pubkey. A temporary media object passed upload, public HTTPS
download, and browser CORS checks, then was deleted. The first encrypted off-host
Postgres snapshot was downloaded and restored successfully; backups run every six
hours. The temporary Spaces administration key was revoked after provisioning.
