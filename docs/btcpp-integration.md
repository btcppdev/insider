# Required bitcoin++ integration

## Ownership rule

bitcoin++ supplies identity plus shared commerce and delivery infrastructure. Insider owns the Insider product and subscriber relationship.

- `btcpp.dev` owns accounts, OAuth, public profiles, and global roles.
- Shared bitcoin++ commerce owns provider credentials and financial evidence: orders, attempts, settlements, refunds, canonical receipt facts, and reconciliation.
- bitcoin++ owns author payee onboarding, sensitive tax documentation, verified payout destinations, payout eligibility, withholding, and required tax reporting.
- Insider owns effective membership, access grants, one-time article access, plans, trials, complimentary and legacy terms, newsletter subscriptions, stream/frequency choices, notification preferences, subscriber-only access tokens, branded receipt presentation, and all management UI.
- The shared mailer delivers frozen campaigns and maintains provider/global suppression facts; it does not decide Insider stream consent or campaign audiences.
- The `btcpp.dev` website stores only a minimal Insider `none`/`free`/`paid` subscriber projection for its private dashboard. Public `/whois` recognition comes from explicit badges issued by the bitcoin++ Insider organization and independently accepted by the person.

See [the billing boundary](billing.md) for the grant model and purchase lifecycle.

## 1. Identity and editorial authority

Add global person roles:

- `insider-reporter`: create posts, view and edit all posts, approve revisions, and schedule or publish their own posts;
- `insider-contributor`: view, edit, and submit for review only posts assigned to them; cannot create, schedule, or publish posts;
- `insider-editor`: edit, schedule, and publish all Insider content.

Existing `insider-writer` assignments migrate to `insider-reporter`. Insider temporarily accepts the old role in existing sessions. A post's owning reporter or an editor manages its contributors. Assigned contributors' changes to scheduled or published posts remain a private revision until a reporter or editor approves them. Approving a scheduled revision returns the post to review, so its owner or an editor must confirm the schedule and any Nostr signature again.

The private `GET /api/internal/insider/contributors` endpoint supplies contributor IDs and display names for the assignment picker, using the existing Insider service bearer token. Per-post assignments remain in Insider and require an active contributor role.

Return these with the existing `roles` array from `GET /api/v1/me`. Do not add an OAuth scope just to represent a role: scopes describe which operations a client may perform, while roles describe what the current person may do.

The [editorial API](editorial-api.md) adds operation scopes `insider:read`, `insider:write`, `insider:review`, `insider:schedule` and `insider:analytics`. bitcoin++ personal tokens and OAuth grants must explicitly include the requested scope. Insider verifies each request through `GET /api/v1/me/insider?scope=…`, which returns the token owner's current ID, name, roles, verified scope and granted scopes without email data. This companion endpoint and the token/consent controls must ship before enabling clients against Insider's `/api/v1`. Browser sign-in continues to use its existing scopes.

Subscriber API clients separately request `insider:subscriber:read` (their own subscription, email choices and receipts) and/or `insider:subscriber:write` (their own renewal cancellation and email choices). These also use `/api/v1/me/insider?scope=…`, without requiring an editorial role. Existing editorial grants do not acquire subscriber permissions automatically. See [the subscriber API](subscriber-api.md).

Insider requests `identity:self:read`, `profile:self:read`, and `offline_access`.
The last permission enables server-side refresh for a 30-day browser session;
existing client registrations must allow it before deploying remembered sign-in.
Existing readers approve the extra permission once. bitcoin++ reuses active
consent covering all requested scopes; new permissions, revoked consent, and
explicit `prompt=consent` still show an approval screen. Insider rechecks identity
and roles every 15 minutes on use and never extends an email-link session through
this mechanism. Keep `SESSION_SECRET` stable across deploys: rotating it ends
remembered sign-ins when their encrypted credentials are next checked.

Article bylines, the homepage lead, podcast listings and the editor resolve linked
authors through the public `GET /api/v1/people/{person_id}` endpoint. The stable
person ID must match before Insider uses the current name, avatar and public
profile URL. These display lookups need no OAuth token or new user consent.
Results are cached for five minutes; failed lookups are retried after one minute
and fall back to the saved byline. A page spends at most two seconds waiting for
profiles. Demo authors and unlinked historical credits use their saved details.
Image failures show the author's initials instead of a broken-image icon. The
private identity endpoint's `photo` may be a storage filename, so the public
profile's `avatar_url` is the presentation source of truth.

Public navigation includes `/sections` and `/authors`. Section labels link to
`/sections/{series}`; author bylines link to `/authors/{public_id}` with a separate
external profile link on that archive. Historical credits receive stable archive
URLs without creating accounts. Author archives group by identity, include joint
bylines, support a `section` filter, and paginate published stories in batches of
24. Drafts, scheduled posts, email-only digests and complete article bodies are
never rendered in these archives.

Profile refreshes do not rewrite stored articles, author IDs, permissions or
publishing snapshots. In particular, they cannot invalidate an approved Nostr
event or replace a staged X draft. Source exports and delivery payloads retain
the saved editorial byline.

The private profile response supplies stable identity and byline fields:

```json
{
  "id": "…",
  "public_id": "niftynei",
  "name": "niftynei",
  "photo": "/media/niftynei.jpg",
  "profile_url": "/whois/niftynei",
  "roles": ["insider-reporter"]
}
```

Relative asset URLs are resolved against `https://btcpp.dev`. Membership, article entitlements, and email subscription arrays must not be required OAuth claims in the target design. After authentication, Insider loads those states from its own database.

Any bitcoin++ account may establish a reader session. Studio and draft-collaboration permissions are enforced separately. Article-specific collaborators belong in Insider rather than as global bitcoin++ roles.

## 2. Shared commerce contract

Membership and article-purchase controls are served from `insider.btcpp.dev`. Insider calls shared commerce server to server to create an account-bound checkout or billing-management session. Provider-hosted pages must return to an allowlisted Insider URL.

Shared commerce remains responsible for:

- server-selected product codes, prices, currencies, tax treatment, and service periods;
- Stripe/OpenNode credentials and provider API calls;
- replay-safe webhook verification and server-side settlement lookup;
- immutable orders, payment attempts, settlements, refunds, reversals, and receipts;
- account ownership and allowed return destinations;
- reconciliation of missed, duplicated, and out-of-order provider events.

Insider remains responsible for:

- plan names and editorial benefits;
- whether a settled product grants membership or one article;
- effective membership across overlapping paid and policy grants;
- trial, grace, expiration, renewal-message, and cancellation presentation;
- the local paywall and purchased-article library.
- the Insider-branded receipt email, hosted receipt page, and receipt history.

Never grant access from a browser success redirect. Insider's implemented callback is `POST /api/internal/commerce/open-access`, authenticated with a dedicated bearer secret. Once settlement is verified, shared commerce sends an idempotent event such as:

```json
{
  "event_id": "commerce-event-…",
  "event_kind": "settled",
  "product_code": "insider.membership.annual",
  "contribution_publication_id": "article-uuid",
  "source_reference": "immutable-order-item-id",
  "person_id": "…",
  "amount_cents": 21000,
  "currency": "USD",
  "access_starts_at": "2026-09-14T18:00:00Z",
  "access_ends_at": "2027-09-14T18:00:00Z",
  "occurred_at": "2026-09-14T18:00:00Z"
}
```

For a $2.10 one-time article purchase, `product_code` is `insider.article` and `resource_id` matches the server-validated publication ID. `insider.open-access` charges the campaign's snapshotted remaining amount and has the same resource. Refund/reversal events use `event_kind: reversed`, reference the original event, and carry the same immutable commerce item. Insider atomically records the contribution and creates or revokes the corresponding local access grant. One order item may contribute to only one article campaign.

The checkout request arrives from Insider at `POST /api/internal/insider/checkouts` with a service bearer token and `Idempotency-Key`. Shared commerce must re-resolve the supplied product, person, resource, campaign allocation, amount, currency, and allowlisted return URLs rather than treating Insider's JSON as a provider-ready quote. The full implemented request and callback fields are specified in [the billing contract](billing.md#implemented-shared-commerce-contract).

The implemented V1 checkout buys fixed one-month or one-year access through either Stripe or OpenNode. Neither is currently automatic recurring billing. Stripe subscription state, cancel-at-period-end, and renewal webhooks may replace the fixed card terms after the full lifecycle is implemented; OpenNode remains prepaid and needs renewal messaging.

### Insider-branded receipt events

Every verified payment or refund must yield an idempotent commerce event for Insider's transactional receipt outbox. The event contains only presentation-safe financial facts: stable receipt/order/payment references, person ID when known, product/resource IDs, line items, exact totals and currency, settlement time, payment-method summary, applicable service period, and provider receipt reference. For Lightning it also contains the exact sats settled and the fiat quote timestamp. It never contains card data, provider credentials, or unrelated billing-profile fields.

Insider uses those facts to send an Insider Edition-branded transactional email and to render `/account/receipts/{receipt_id}`. The receipt shows the official Insider lockup and product language while clearly identifying the legal merchant of record, support contact, taxes, refund state, and membership paid-through/renewal terms. Receipt delivery ignores editorial newsletter opt-outs but does not alter consent and does not include an email-open tracker. Provider-generated receipts may remain as a compliance fallback; they do not replace the branded Insider receipt.

The isolated `btcpp.dev` worktree now implements the internal service checkout, immutable quote/order/attempt records, Stripe and OpenNode adapters, exact verified-settlement transition, fulfillment dispatch, and reconciliation primitives. It emits presentation-safe receipt facts while leaving grants and access in Insider. Refund/reversal dispatch, adjustment receipts, recurring Stripe state, and staging-provider rehearsal remain. Do not create a second provider ledger in Insider.

## 3. Policy and administrative access

Complimentary memberships, trials, imported paid-through Substack terms, ticket bundles, and contributor benefits are not payments. Insider records them as audited policy grants with source, source reference, policy, actor, reason, start, optional expiry, and revocation evidence.

Required sources include:

- `manual` for a deliberate complimentary/admin grant;
- `legacy_import` for a source row from Substack migration;
- `btcpp_benefit` for a verified ticket, speaker, volunteer, writer, or contributor benefit;
- `promotion` for an Insider trial or campaign;
- `commerce` only when shared commerce has verified actual payment.

Do not create fake Stripe/OpenNode customers, charges, subscriptions, purchase requests, or receipts for policy access. Multiple grants may overlap; Insider computes effective access from their union.

bitcoin++ benefit events should contain a stable ticket/role/benefit reference and explicit effective dates. Insider applies them idempotently and records later revocation or expiration without deleting the original evidence.

## 4. Minimal subscriber projection to btcpp.dev

Insider sends `btcpp.dev` a versioned projection after an effective tier or newsletter-status change:

```json
{
  "person_id": "…",
  "subscriber_tier": "paid",
  "newsletter_status": "subscribed",
  "version": 42,
  "as_of": "2026-09-14T18:00:00Z"
}
```

The receiver rejects stale versions and stores no Insider expiry, cancellation setting, grant source, provider, purchase, article entitlement, stream, cadence, or notification preference.

`subscriber_tier` is `none`, `free`, or `paid`. `paid` identifies current paid-tier product access, not proof of payment: trials, complimentary terms, legacy imports, ticket bundles, and contributor benefits may all confer that tier. `newsletter_status` is independently `subscribed` or `not_subscribed`, so a paid member who turns off every email remains paid without being represented as subscribed to mail.

The bitcoin++ dashboard privately shows the explicit free/paid tier, coarse newsletter status, and a “Manage on Insider” link to `https://insider.btcpp.dev/account`. The status projection must not directly render anything on `/whois/{public_id}`.

This projection is informational. Insider never authorizes content from it.

The Insider organization inside bitcoin++ may use the projected tier to offer distinct free-subscriber or paid-subscriber badges. Issuance is not publication: the person must independently accept or add the badge through the bitcoin++ badge system before `/whois` displays it. No Insider badge-visibility preference or projection field is involved. Badges never authorize content, and the organization must define whether they expire with current status or represent historical support.

## 5. Subscriber contacts, streams, and mail delivery

Insider is the source of truth for the six streams:

```text
insider.last-week-in-bitcoin
insider.bitcoin-core
insider.deep-dives
insider.interviews
insider.podcasts
insider.friday-show
```

Insider records `never selected`, `subscribed`, and `unsubscribed` distinctly, with source and timestamp. It owns contextual signup, double opt-in, per-stream controls, delivery frequency, global pause, unsubscribe-from-current, unsubscribe-all, and passwordless preference links. Paid checkout, ticket checkout, one-time article purchase, and contributor status never add an email stream without explicit consent.

The existing bitcoin++ contact list may be reused for delivery addresses and global bounce/complaint suppression. That infrastructure fact does not make it the source of Insider consent. Insider may link a local subscriber to an existing contact ID and creates/updates the contact through an authenticated delivery API as needed.

At send time Insider:

1. resolves the union of locally eligible subscribers for the selected streams;
2. applies local consent, frequency, and pause policy;
3. excludes the shared mailer's current global suppressions;
4. deduplicates recipients and freezes an auditable campaign snapshot;
5. hands the authorized representation and snapshot to the shared mailer.

The shared mailer durably accepts the campaign, sends it, and reports provider acceptance, delivery, bounce, complaint, and estimated-open events. It must not reinterpret stream membership. Insider presents those aggregate results in its analytics dashboard.

Subscriber-first article links and their opaque token hashes are created and verified by Insider. Tokens contain no email or person ID, expire after a bounded interval, and produce only a short-lived free-subscriber session after Insider rechecks current consent. They never satisfy paid membership or one-time article access.

## 6. Notification delivery

Insider owns notification categories and reader choices, including editorial announcements and future draft-review events. A shared bitcoin++ notification service may transport an already-authorized email or other channel message, but it does not own Insider preferences.

Insider emits delivery requests only after applying local preference policy. Provider delivery facts return to Insider for status and analytics. This is the same policy-versus-infrastructure boundary as campaign mail.

## 7. Article-tip payment service

Tips are payment infrastructure, not membership or newsletter subscriptions. Keep Lightning credentials, invoice creation, and settlement truth behind a shared bitcoin++ payment service. Insider exposes a same-origin browser API and forwards only trusted publication metadata:

```http
POST /api/internal/insider/tips
Authorization: Bearer <service token>
Idempotency-Key: insider-tip:<request-id>
Content-Type: application/json

{
  "publication_id": "…",
  "publication_slug": "relay-policy",
  "canonical_url": "https://insider.btcpp.dev/p/relay-policy",
  "title": "Relay policy",
  "amount_sats": 2100,
  "authors": [{"person_id": "…", "name": "Nifty"}],
  "allocation": {
    "basis": "gross", "policy_version": 1,
    "pool_bps": 2000, "pool_sats": 420,
    "authors": [{"person_id": "…", "weight": 1, "amount_sats": 420}]
  }
}
```

The browser never supplies recipient or author identity. The bitcoin++ service creates exact-satoshi OpenNode charges using the existing merchant account and records the article and linked authors in `insider_article_tips`. This records attribution without releasing author payouts. A tip does not grant individual article access. The invoice requests a twenty-minute expiry; the provider’s returned expiry is authoritative. A WebLN result is UX feedback, not settlement truth: callbacks authenticate the charge ID, then fetch its amount, order and status directly from OpenNode before recording payment. A background reconciliation job covers missed callbacks.

The tip policy agreed on December 17, 2026 is a **20% pool of the full tip, before fees, split equally among all authors**. Global administrators alone can change the default at `/studio/settings/tips`. Editors and global administrators can override a piece's pool percentage and its individual author split at `/studio/articles/{id}/tip-shares`; writers and contributors cannot change their own rates. Blank piece pool uses the current default. Blank author weights share the remaining pool equally. Each settings change is appended to `insider_tip_share_policy_history` with actor, timestamp, scope and version, and optimistic concurrency rejects stale forms. These settings do not edit publication content, delivery schedules, X staging or Nostr approvals.

Insider freezes the policy version, basis, pool and exact allocations when creating an invoice. bitcoin++ verifies the allocation independently against the trusted byline and amount, stores it with the attempt, and retains it on replay even if current settings change. The pool is rounded down to whole sats; largest fractional remainders receive any remaining pool sats, with stable person-ID tie breaks. Allocations sum exactly to the pool. A changed byline with an incompatible custom split blocks new invoices until an editor reviews it.

Verified paid tips append one accrual per author in `insider_tip_author_earnings`, in the same transaction as settlement. Replays cannot duplicate credits. A verified provider `refunded` state reverses existing accruals once; this is not a full merchant refund workflow. Records without an allocation from before migration 195 are not retroactively assigned earnings. `GET /api/internal/insider/tip-earnings/{person_id}` requires the service token and returns aggregate earnings, reversals and the latest 25 entries. Insider's Earnings page derives the person ID from the signed-in session. It shows accrued balances but exposes no withdrawal action. Accounts classification, general payment-health monitoring, full refund processing and author payouts remain separate unfinished integrations.

`GET /api/internal/insider/tips/{id}` returns status and any available invoice; `GET /api/internal/insider/tips/{id}/qr` returns a PNG only while the invoice remains payable. Both require the same service token. Insider proxies these as same-origin `/api/tips/{id}` and `/api/tips/{id}/qr`, and supplies wallet links itself. No provider credentials reach the browser. The checkout shows the QR before any wallet permission request and retains its idempotency key across retries and reloads. An uncertain provider response remains pending rather than creating a second charge with the same key.

`GET /api/internal/insider/tip-totals?publication_id=<uuid>` accepts up to 50 repeated publication IDs with the same service authorization and returns `{"totals":{"<uuid>":{"amount_sats":3100,"tip_count":2}}}`. It sums gross sats from ledger rows currently marked `paid`, including historical tips before author allocations were introduced; pending, failed, expired, and refunded rows are excluded. No payer data or invoice identifiers are returned. Unknown IDs return explicit zeros. Insider validates published non-digest slugs and proxies only their aggregates through `/api/tip-totals?slug=<slug>`, mapped by slug. Cards load totals in batches without blocking page rendering and refresh after confirmed payment. Missing or unavailable data stays hidden rather than showing a false zero.

Deploy the companion totals endpoint and migration `200_insider_tip_totals.sql` before the public totals UI. It reuses the existing tip endpoint's sibling path and service token; no new credentials or payment backfill are required.

Roll out bitcoin++ migrations `194_insider_article_tips.sql` and `195_insider_tip_earnings.sql` and their routes before the Insider checkout (migration `023_tip_share_policy.sql`). Reuse `INSIDER_SERVICE_TOKEN` on bitcoin++ and the matching `BTCPP_TIP_TOKEN` on Insider, with `BTCPP_TIP_ENDPOINT=https://btcpp.dev/api/internal/insider/tips`. The existing bitcoin++ OpenNode configuration is the only provider configuration; no enable switch is needed. Verify a fresh invoice and QR on beta, then have a reader pay a small invoice to confirm the live webhook, paid ledger entry and author accruals.

## 8. Author payout eligibility

The user's bitcoin++ profile is the source of truth for tax details and payout destinations: on-chain Bitcoin addresses, Lightning addresses, and BOLT12 offers. Insider's Earnings page links to `/dashboard/profile` to manage those details. Insider must reuse that profile for author payouts rather than collecting a second set of tax or payout information.

Insider may accrue an author's share before the author completes payee onboarding, but it must not create or release a payout until bitcoin++ confirms current eligibility. For a U.S. independent contractor this generally means bitcoin++ has the applicable Form W-9 information on file and handles any required Form 1099 reporting; foreign payees may require a W-8 series form or other jurisdiction-appropriate documentation.

Taxpayer identifiers, submitted forms, legal addresses, withholding evidence, and compliance-review details never enter Insider's database, logs, browser payloads, or OAuth claims. Insider consumes a narrow authenticated server-to-server result such as:

```json
{
  "person_id": "…",
  "status": "eligible",
  "version": 7,
  "as_of": "2026-09-14T18:00:00Z",
  "manage_url": "https://btcpp.dev/dashboard/profile"
}
```

Only `eligible` permits payout. `missing`, `pending_review`, `blocked`, or `expired` leaves earnings accrued and visible inside Insider but locks withdrawal and directs the author to `manage_url`. The payout service must recheck eligibility at payout creation and again before releasing funds; Insider must not authorize from a stale cached result. bitcoin++ remains responsible for legal-name matching, withholding, tax reporting, and secure document retention.

Insider owns the author's private, prospective earnings-allocation preference. The Earnings page exposes only the author payout preference; charitable-allocation controls have been removed. Existing preference history is preserved, and the eventual accrual ledger snapshots the applicable preference version. bitcoin++ owns the approved-recipient registry and must confirm that a selected charity is still eligible before disbursement. If it is not, funds remain accrued and blocked for review rather than silently reverting to another recipient. This direction is independent from public bylines and public-release funder credit, and it must not be described as a way to avoid payee reporting or as a guaranteed personal charitable deduction.

## 9. OAuth client registration

Register `bitcoin++ Insider` with:

```text
redirect URI: https://insider.btcpp.dev/auth/callback
allowed scopes: identity:self:read profile:self:read offline_access
token endpoint auth: client_secret_basic
```

For beta use `https://beta.btcpp.dev/auth/callback`. For local development use a separate client with `http://localhost:8890/auth/callback`. Do not reuse production secrets locally.

## 10. Migration and implementation order

1. Keep the identity/profile/role OAuth response and remove Insider product state as a required identity response.
2. Finish the generic shared-commerce ledger and expose account-bound checkout plus idempotent fulfillment and receipt events.
3. Add Insider-owned contacts/preferences, access grants, effective membership, and article entitlements.
4. Build `/account` membership, billing, newsletters, notifications, purchases, and receipt-history pages on Insider, plus branded transactional receipt rendering.
5. Change email handoff so Insider freezes recipients and the shared mailer only transports and reports outcomes.
6. Add the minimal Insider paid/free subscriber projection for the private `btcpp.dev` dashboard, then connect projected eligibility to the bitcoin++ Insider organization's explicit badge-issuance flow.
7. Adapt the existing Stripe/OpenNode prototype to this boundary, then test purchase, renewal, cancellation, refund, expiry, complimentary, trial, ticket, contributor, and overlapping-grant cases.
8. Import Substack consent and paid-through grants with original source identifiers and timestamps.
9. Register OAuth clients, disable demo mode, and rehearse the complete flow on beta before cutover.

### Tips contributing to public access

When an article has an open-access campaign, Insider adds `funding: true` and an optional signed-in `contributor_id` to its trusted tip request. The browser supplies only the amount. bitcoin++ freezes the gross USD equivalent using OpenNode’s invoice-time BTC/USD rate, rounded down to whole cents, in migration `201_insider_tip_funding.sql`. Satoshi settlement and the frozen author allocation remain unchanged. Sub-cent tips retain their satoshi earnings and a zero-cent funding event.

Verified payment queues an idempotent `insider.article.tip` event to the existing authenticated commerce fulfillment endpoint. The durable queue retries independently of the browser, including when the receiver is unavailable; refunds follow the accepted settlement. Insider migration `028_tip_funding.sql` permits anonymous Lightning contributions. Each event counts once toward the goal; the tip that crosses the target opens the article permanently. Refunds reduce the recorded amount without restoring a paywall. Contributions can continue after release. Tips never create an individual purchase entitlement or membership.

The merged article controls use the same Lightning invoice flow. Public `GET /api/articles/{slug}/funding` exposes only campaign state and totals so confirmed contributions can refresh the progress bar and offer the complete article when unlocked. Contributor IDs remain private; anonymous invoices count separately because no reader identity is collected. Existing public credit/profile consent is not inferred from signing in.

Deploy the bitcoin++ migration/routes and Insider migration/receiver before enabling the new Insider UI. Reuse the existing `INSIDER_FULFILLMENT_ENDPOINT` and `INSIDER_FULFILLMENT_TOKEN` on bitcoin++ and matching commerce fulfillment token on Insider. Queued deliveries safely retry across the rollout. Historical tips are not automatically credited to goals: they lack a frozen USD quote, and using today’s rate would invent a historical value. Existing invoices retain their original behavior.
