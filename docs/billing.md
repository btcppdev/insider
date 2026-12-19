# Shared commerce and Insider product boundary

## Decision

Insider is the system of record for the Insider product. It owns effective membership, access grants, one-time article access, newsletter consent and streams, notification preferences, and every reader-facing management screen.

`btcpp.dev` remains the identity authority and may host shared commerce and delivery infrastructure. Shared infrastructure records payment and delivery facts; it does not decide Insider access policy or own the Insider subscriber relationship. The `btcpp.dev` account dashboard receives only a minimal Insider projection that explicitly identifies `none`, `free`, or `paid` subscriber tier. Public recognition is a separate bitcoin++ organization-badge workflow.

| Layer | Responsibility |
| --- | --- |
| bitcoin++ identity | Accounts, verified identities, OAuth, profiles, and global roles |
| Shared commerce | Provider credentials, orders, immutable price/tax snapshots, attempts, settlements, refunds, canonical receipt facts, and reconciliation |
| bitcoin++ payee compliance | Author tax-document collection and review, payout destinations, payout eligibility, withholding, and required tax reporting |
| Insider | Membership and article grants, effective access, plans, trials, complimentary terms, legacy imports, ticket/contributor benefits, email consent, streams, notification policy, branded receipt presentation, and management UI |
| Shared mail delivery | Message dispatch, provider callbacks, and global bounce/complaint suppression |
| `btcpp.dev` website | Minimal cached `none`/`free`/`paid` subscriber tier, email-subscription boolean, and a “Manage on Insider” link |
| bitcoin++ Insider organization | Explicit free/paid badges that the organization issues and the person independently accepts or adds |

Keeping shared commerce in the `btcpp-web` repository is an implementation choice, not product ownership. If that coupling later becomes undesirable, the same contract can move to a separate commerce service without changing Insider's domain model or interface.

## Cross-product implementation rule

Alerts and Insider must extend one shared commerce implementation in `btcpp.dev`; they must not grow separate copies of payment attempts, provider reconciliation, subscriptions, refunds, or receipt facts. The shared layer owns provider-neutral financial primitives. Small product adapters may own server-selected prices, terms, resource validation, and the fulfillment event sent to the product that granted access.

Concretely:

- `shop_orders`, service purchase snapshots, payment attempts, provider-object mappings, settlement/refund events, billing subscriptions, and canonical receipt facts have one schema and one set of repository functions.
- Provider ingress first records a generic, replay-safe commerce event. A durable product dispatch then routes the verified result by product code. Stripe/OpenNode webhook handlers must not contain a second product-specific financial ledger.
- Provider identifiers are modeled generically because one purchase can have a Checkout Session, PaymentIntent, Charge, Subscription, Invoice, refund, or Lightning payment hash. Do not add an Insider-only identifier column to the shared attempt record.
- Product policy lives in narrow modules such as `internal/servicebilling/alerts.go` and `internal/servicebilling/insider.go`. A browser cannot supply a price or access period, but supporting Insider must not fork the generic checkout/reconciliation machinery.
- Shared commerce snapshots the canonical receipt facts once. Insider renders those facts with Insider branding; Alerts or another product may use bitcoin++ branding. Presentation may differ, while totals, tax, provider references, adjustments, and merchant identity cannot.
- A shared purchase-backed entitlement may be appropriate for Alerts. Insider still authorizes its paywall from its own audited grants and sends only the minimal `none`/`free`/`paid` projection back to bitcoin++. Shared commerce fulfillment evidence is not a second Insider access authority.

### Current branch reconciliation

On September 29, `codex/insider-commerce-converged` was rebased onto the audited
shared `codex/alerts-current` tip `1299d1ec`. The two backend trees match exactly.
The old tip `a1669b33` is retained as
`archive/insider-commerce-before-shared-20260929` for comparison.

The full backend acceptance suite passed from that Insider checkout against a
fresh database, with race detection and randomized test order. Log:
`/private/tmp/insider-backend-convergence-20260929.log`; database:
`commerce_account_deletion_acceptance_20260929143729_74030`. This includes the
normal migration runner and the current Alerts executable for connected tests.

The earlier additive Insider checkout, external fulfillment, projection and
receipt work was already incorporated into shared commerce. The old migration
sequence must not be replayed: shared service schema is in unpublished migration
128. Shared commerce now also contains recurring Stripe lifecycle handling,
refund accounting, ordered product dispatch and receipt facts. Insider website
`main` includes Bitcoin adjustment amounts and reviewed retain/revoke decisions.

Two older behaviors are intentionally not restored: the unused bitcoin++ email
relay was removed at the user's request, and profile merges cannot reassign
immutable service purchase/provider records. A coordinated account migration is
needed for accounts with those records; the old direct account reassignment is
not part of the shared implementation.

Continue shared financial work on `codex/alerts-current`; do not revive the
parallel commerce or quarantined refund drafts. Branch alignment is not deployment
or proof of real provider integration. The website now uses the direct mailer; see [current integration setup](integrations.md) for provider-result capabilities and live verification still required.

## Reader experience

Subscriptions and standalone article purchases now enter through `/checkout`.
`?article=<slug>` selects a $2.10 article; `?return_to=/p/<slug>` keeps a membership
purchase attached to the story the reader was reading. Offers and prices are public;
sign-in begins only after choosing payment. The prominent article paywall button
and both header sign-in links preserve the current article. Existing access skips
payment and returns to the article.

When that article has an active open-access goal, Explore membership attributes
the initial paid monthly or annual membership to it. Insider resolves the campaign
from the published article; browser-supplied campaign IDs and amounts are ignored.
The verified membership subtotal ($21 monthly or $210 annual, excluding tax)
credits the goal once and grants membership in the same transaction. Card and
Lightning completion wait for that access grant before returning to the full
article, even when the public funding goal has not yet been reached. Ordinary
account signups and articles without an active goal have no funding attribution.

Shared commerce freezes the article in the Stripe checkout intent and includes
it only on the verified subscription-create invoice, never renewals. Fixed-term
payments freeze it in the existing fulfillment snapshot. Refunded membership
contributions subtract the proportional pre-tax amount and honor the reviewed
retain/revoke access decision; an article already opened remains public. Public
recognition remains opt-in, so the ordinary membership flow counts a private reader.
Release this with the companion payment changes, running Insider migration 029
before the updated Insider server starts. No new credentials are needed.

The focused page reuses the signed-in bitcoin++ identity and offers monthly or
annual membership with two payment actions. Card goes directly to Stripe Checkout;
when recurring billing is configured, the button and adjacent disclosure explicitly
authorize automatic renewal. Lightning buys a fixed term and immediately displays
the invoice in Insider, with a QR, wallet link, copy button, and expiry countdown.
No second bitcoin++ product page or account form is needed.

New Insider OpenNode checkout and tip invoices request a twenty-minute lifetime.
The countdown always uses OpenNode's returned expiry; existing invoices retain
their original deadline. Checkout keeps checking for payment for up to twenty-five
minutes, covering the invoice window and settlement confirmation.

For a signed-out reader or an expired session, a payment click automatically starts
bitcoin++ sign-in and resumes once with fresh CSRF. A one-use, ten-minute intent
in that browser tab preserves the account, product, term, provider, return path,
and original unexpired quote. Changing account or selection requires review;
an absent intent never submits checkout from a URL alone. A second authentication
failure stops rather than looping. Without browser storage, sign-in returns to
the selected plan for another payment click.

The shared commerce checkout response advertises `inline_checkout: true` when its
authenticated `GET /api/internal/insider/checkouts/{request_id}?person_id=...` view is
available. Insider alone supplies the session's person ID. That view reads the
existing order/attempt and authenticates OpenNode evidence before showing an invoice
or reconciling settlement. It uses the ordinary durable fulfillment outbox. No new
financial ledger, payment credentials, or browser-supplied price is introduced.

Retries within the quote lifetime retain the same request ID and expiry for the
same account, product, term and provider. A verified expired invoice offers an
explicit new checkout. Completion polls Insider's own access grants before returning
to the story; a success redirect or an upstream `paid` flag alone never grants access.
Errors and delayed fulfillment ask the reader to check the saved payment rather than
pay again. Without JavaScript, or with an older commerce server, hosted checkout
remains the fallback.

Deploy Insider and its migrations before the companion commerce update, which adds
optional `checkout_id` to recurring settlement callbacks for funnel attribution.
Older Insider receivers reject unknown callback fields. Until commerce has the
shared checkout view, Insider falls back to hosted checkout.
Existing recurring and legacy-checkout availability settings still apply; this UI
does not enable disabled purchase adapters or change tax policy. Local verification
uses mock providers, including real database settlement and buyer-isolation tests.
Real Stripe/OpenNode sandbox checkout and webhook rehearsal is still a rollout check.

### Reader conversion measurement

Editors can open `/studio/funnel` to inspect the last 7 or 30 days by article,
signed-in/signed-out status at entry, approximate device, offer and payment method.
The stages are visible paywall, offer selection, checkout offer view, sign-in start
and completion, payment checkout creation, verified payment, and full article view.
Counts deduplicate a signed, 24-hour browser journey; they are not unique people or
a strictly ordered funnel. Direct checkout visits and existing sign-ins skip stages.
Existing members merely reading an article do not enter the acquisition report.
Offer/provider filters retain interested journeys for earlier stages, but only
credit the matching purchase and subsequent article access. Readers who switch
plans cannot count as buying the abandoned selection.

Views and choices require JavaScript and a short-lived signed page token. Auth and
checkout events originate on the server; payment confirmation comes only from the
authenticated commerce fulfillment callback. Matching uses person, product,
provider and order/subscription-checkout references, including callbacks that race
the browser response or arrive after the tab closes. Replayed callbacks and later
renewal invoices do not add conversions. An old commerce sender without recurring
`checkout_id` still fulfills access but cannot attribute that recurring payment.

Migration `025_reader_funnel.sql` and the existing `SESSION_SECRET` enable storage.
The report contains aggregate counts, never individual reader rows. Raw journey
data and minimal payment correlation expire after 30 days through the scheduler;
account deletion erases linked journeys and payment references. Browser DNT/GPC
signals and known crawlers suppress tracking. No email, IP address, or raw user agent
is stored in funnel records. This is conversion measurement, not the financial
ledger, retention analysis, or an exact census of visitors.

Stripe supports both [hosted and embedded Checkout](https://support.stripe.com/questions/embedded-checkout-vs-stripe-hosted-checkout).
This flow uses hosted Stripe directly, without adding a bitcoin++ interstitial;
OpenNode's invoice is rendered inline using the shared commerce service.

The product experience lives at `insider.btcpp.dev`:

- `/account`
- `/account/membership`
- `/account/billing`
- `/account/newsletters`
- `/account/notifications`
- `/account/purchases`
- `/account/receipts/{receipt_id}`

Insider creates checkout and billing-management sessions through an authenticated server-to-server commerce API. The browser returns to Insider after any unavoidable provider-hosted step. A bitcoin++ authentication redirect is expected; subscription and preference management must not bounce through a `btcpp.dev` product page.

Email-only readers, including imported Substack subscribers, must be able to use passwordless preference and unsubscribe links hosted by Insider. They must not need to create or recover a bitcoin++ account merely to stop mail.

## Distinct records

Do not collapse these concepts:

- a **billing subscription** records a recurring provider agreement;
- an **order/payment** records money movement;
- an **access grant** records why a person may read protected Insider content;
- an **email subscription** records explicit consent for an Insider stream;
- a **notification preference** records how and when Insider may contact someone.

Buying a membership, ticket, or article never implies marketing consent. Canceling every email does not cancel paid access. A complimentary membership must not create a fake order, payment, Stripe customer, or OpenNode charge.

## Purchase-backed access

Stripe, OpenNode, and future payment providers terminate at shared commerce:

```text
insider.btcpp.dev/account/membership
              │ authenticated checkout request
              ▼
       shared bitcoin++ commerce
 orders · attempts · settlements · refunds · receipts
              │ verified, idempotent fulfillment event
              ▼
          Insider access grant
              │
              ├── local paywall enforcement
              └── minimal status projection to btcpp.dev
```

Never grant access from a browser success redirect. Shared commerce verifies a provider webhook or performs a server-side lookup, records the financial event idempotently, and then sends Insider an authenticated fulfillment event. Insider stores a commerce-backed grant referencing the immutable commerce entitlement or order item.

Stripe may represent monthly or annual recurring billing. OpenNode's charge model represents a prepaid term with a paid-through boundary and renewal reminder; it must not be presented as automatic renewal. Refunds, reversals, cancellations, duplicate callbacks, and out-of-order events must be replay-safe.

### Launch membership prices

The initial paid Insider membership is $21 per month or $210 per year. Both terms grant the same paid tier and benefits. The annual price equals ten monthly payments—a $42 or 16.7% discount versus twelve monthly payments—and must not be presented as a different content tier.

Shared commerce owns versioned product codes and immutable price/currency snapshots. Stripe may renew the selected term automatically. An OpenNode payment buys the annual term prepaid through a fixed date; display the current sat quote and exact paid-through date before payment, with no claim of automatic Lightning renewal. Taxes, if applicable, are calculated separately. Insider consumes only verified fulfillment and never embeds provider prices as access policy.

An imported Substack membership keeps its original paid-through date. It does not silently renew or change price during migration; when renewal is due, Insider presents the new $21 monthly and $210 annual terms for explicit acceptance.

The shared `service_entitlements` table may remain purchase-backed. Its required `purchase_id` is evidence that money moved, not a reason to force every kind of Insider access through a purchase.

## Annual event benefit

Direct paid yearly memberships include one 50% discount on a standard bitcoin++
event ticket per paid term. Monthly members and season-pass holders are excluded.
The account page shows the available code, expiry and an event picker that opens
bitcoin++ checkout with the code applied. Additional tickets remain full price.
Cancelling renewal preserves the current benefit; refunding the annual purchase
or reaching its expiry disables unused redemption.

Commerce owns issuance and redemption. Insider reads the authenticated
`/api/internal/insider/ticket-benefit` endpoint alongside its configured checkout
endpoint, using the existing commerce token and the session's person ID. No new
credentials are needed. Deploy commerce migration `196_insider_ticket_benefits.sql`
and its implementation before the new membership offer is advertised. Existing
verified annual purchases receive their missing benefit on account lookup.
Imported and complimentary reading grants alone do not issue paid-term benefits.
The first version uses ordinary settled-payment usage counting, without discount
reservations, as requested. No additional benefit email is sent.

## Renewal reminder emails

For recurring monthly and annual card memberships, Insider sends one branded
reminder 14 days before the current billing period ends, with the renewal date
and a link to manage or cancel the membership at `/account`. This is a billing
notice, independent of newsletter preferences. It does not opt anyone into mail.
Prepaid Lightning terms, imported access and complimentary memberships do not
receive this automatic-renewal notice; their access is not a recurring agreement.

The latest verified subscription lifecycle record is the durable schedule. Every
30 seconds the email worker queues due reminders, catching up after downtime only
while the renewal is still in the future. A stable checkout/term/period-end key
deduplicates webhook revisions, concurrent workers and mail retries. New periods
receive new reminders. Cancelled, paused and unpaid subscriptions are excluded.
Immediately before each mailer handoff, shared commerce refreshes the subscription
from Stripe. Changed dates and cancellations suppress obsolete reminders; an
unavailable billing service retries without sending unverified billing details.
Already accepted mail cannot be recalled by a later subscription change.

This requires migration `024_renewal_reminders.sql`, the existing transactional
mailer configuration and authenticated commerce management endpoint, plus delivery
of subscription lifecycle events. The worker also covers existing lifecycle
records without replaying webhooks. Rehearse with Stripe test subscriptions and
the test mail queue before enabling it in production.

## Insider Edition receipts

Every settled Insider payment must produce an Insider Edition-branded receipt, not merely a generic Stripe or OpenNode message. This covers the first membership payment, every recurring renewal, a prepaid Lightning membership term, a one-time article unlock, a public-access contribution, and any future paid product. A verified refund or credit produces a linked branded adjustment receipt. Membership cancellation without a new charge produces a separate confirmation, not a fake payment receipt.

Shared commerce remains the canonical financial ledger. After settlement it emits an authenticated, idempotent `receipt.issued` event containing a stable receipt ID and number, person ID when known, order/payment references, product and resource identifiers, sanitized line-item labels, subtotal/discount/tax/total, settlement currency and time, payment-method summary, service period when applicable, and a provider receipt reference. Lightning receipts additionally show the exact sats paid and the time-bound fiat quote used for the order. Insider stores only the minimal receipt projection needed for its account UI; card data, billing credentials, provider secrets, and unnecessary billing-address fields remain in shared commerce.

Insider owns the customer-facing presentation. It renders a responsive HTML email and a printable authenticated page at `/account/receipts/{receipt_id}` using the official Insider Edition lockup, dark masthead, warm-paper body, and factual product language. The receipt must also state the legal merchant of record, support contact, tax treatment actually recorded by commerce, payment/reference number, paid-through or renewal date, and links to manage the membership or view the purchased article. Branding must never obscure who charged the reader or mislabel a purchase or tip as a tax-deductible donation.

Receipt mail is transactional: it is sent for a payment even when the reader has disabled every editorial stream, and receiving it never changes newsletter consent. It carries no marketing open pixel. Shared commerce retries the receipt event until Insider durably records it; Insider uses its own transactional outbox so replays cannot send duplicates. If email cannot be delivered, the receipt remains available in the Insider account. An anonymous Lightning payer may receive a high-entropy, time-bounded receipt link after verified settlement without being added to a mailing list.

## Reader-funded public access

“Fund public access” is a collective campaign with a publication-wide effect. An editor first marks a protected publication as eligible and freezes its article price, production cost, and calculated public-release target. A signed-in reader can buy the article for themselves, start or extend an annual membership from that article, or fund the remaining release amount. Shared commerce verifies the Stripe/OpenNode payment and sends an authenticated, idempotent fulfillment event; Insider then records the contribution, creates any buyer access grant, updates campaign progress, and—when the target is crossed—changes the publication to permanently public in one transaction. A browser success redirect can never open the article.

The release price is the maximum of 10 annual memberships, 1,000 individual unlocks at the fixed $2.10 launch price, or documented production cost plus 25%. With the $210 annual membership and a $2.10 individual unlock, every eligible article has a $2,100 floor. Shorter analysis may remain ineligible or become public by editorial policy; exceptional research may cost more. Checkout always receives one server-selected, immutable price snapshot.

An annual membership contributes to exactly one article only when the reader deliberately starts or extends it from that article's campaign panel. It counts its full $210 settled amount, or 10% of the standard $2,100 target. A $2.10 individual unlock grants that person durable access to the one article and contributes 0.1%. “Make it free for everyone” snapshots and charges the current remaining amount. An order item may contribute to only one campaign; concurrent payments already in flight are still accepted and credited after another payment crosses the target.

Public credit uses each contributor's explicitly confirmed bitcoin++ public identity, never a billing name, cardholder name, email address, or provider-supplied identity. Checkout must preview the exact identity that will be made public. Insider snapshots the stable person ID, public ID, display name, and `/whois` profile URL alongside the funding event so the historical credit remains legible if the profile later changes. Attribution is opt-in; the contribution still counts when it is private.

Every Insider surface that renders an open-access label must call the same access-label function. A release with one public contributor appears as `Open access · Funded by <name>`; one private contributor appears as `Open access · Funded by a reader`; a collective release appears as `Open access · Funded by N readers`. The article page additionally lists every opted-in contributor and links their snapshotted `/whois` profile. If RSS, email, Nostr, or another syndication target later renders an access label, it must use the same credited presentation rather than synthesizing `Open access` independently.

Funding buys public access only. It gives the funder no editorial control, copy approval, logo placement, promotional link, subscriber badge, or author credit. Payment evidence and refunds remain in shared commerce; the public funding record remains in Insider's audit trail. A refund or reversal is reviewed as a financial exception and must not silently re-lock a URL that has entered the open archive.

### Implemented shared-commerce contract

Insider now exposes the product-side implementation. `POST /p/{slug}/open-access/checkout` accepts only a signed-in, CSRF-protected form. It ignores browser-supplied prices, resolves the signed-in bitcoin++ person, and sends the selected immutable request server to server to `BTCPP_COMMERCE_CHECKOUT_ENDPOINT`:

```json
{
  "request_id": "opaque-idempotency-key",
  "product_code": "insider.article",
  "resource_id": "publication-uuid",
  "contribution_publication_id": "publication-uuid",
  "person_id": "bitcoin-plus-plus-person-id",
  "amount_cents": 210,
  "currency": "USD",
  "payment_provider": "stripe",
  "quote_expires_at": "2026-09-14T19:30:00Z",
  "success_url": "https://insider.btcpp.dev/p/example?notice=...",
  "cancel_url": "https://insider.btcpp.dev/p/example",
  "public_credit": {"person_id":"...","public_id":"...","name":"...","profile_url":"..."}
}
```

The supported product codes are `insider.article`, `insider.membership.monthly`, `insider.membership.annual`, and `insider.open-access`. The implemented shared adapter authenticates the request, revalidates the fixed $2.10/$21/$210 prices and resource shape, caps the dynamic public-release amount, binds the quote to the supplied person and optional article allocation, allowlists return origins, writes the order and provider attempt before making a network call, and returns `{"checkout_url":"https://..."}`. The current monthly and annual products are fixed one-month and one-year terms, not automatic renewals.

After verified settlement, shared commerce sends `POST https://insider.btcpp.dev/api/internal/commerce/open-access` with `Authorization: Bearer <INSIDER_COMMERCE_FULFILLMENT_TOKEN>` and the same event ID in `Idempotency-Key`. The event includes product/resource IDs, immutable purchase reference, person, exact provider/order/merchant/amount/tax facts, buyer receipt address, quote and paid times, optional settled sats, optional confirmed public-credit snapshot, and access dates. Insider validates fixed access products, prevents one purchase from funding multiple campaigns, stores append-only access evidence, issues local access, records the private branded receipt, queues its transactional email, and returns the resulting state. Replays are no-ops only when every material field matches; conflicting reuse is rejected.

The Insider handler, campaign/member event tables, local article and fixed-term membership grants, `/account` checkout, editor control, reader progress UI, opt-in contributor roll, Stripe/OpenNode checkout adapters, verified settlement dispatch, branded receipt email/history/print view, and demo checkout are implemented. Insider also stores immutable linked receipt adjustments, shows original/refunded/net amounts in the account UI, and durably queues tracker-free branded adjustment email. Confirmation, editorial-test, original-receipt, and adjustment messages all use the same leased transactional outbox with stable idempotency keys and retry backoff; payment fulfillment no longer depends on synchronous mail availability. Shared commerce owns provider refund recording and durable dispatch; verify the deployed version during the beta rehearsal. Production secrets, provider staging rehearsals, merchant/tax policy, and OpenNode renewal UX remain required before calling billing production-ready.

## Author earnings and charitable direction

Author revenue sharing remains V2 because the percentage and accounting policy are not yet adopted. Insider nevertheless provides a private `/studio/earnings` preference so a writer can record either “pay my eligible balance to me” or “direct 100% of future eligible earnings to OpenSats.” Preferences are append-only and prospective; each future accrual must snapshot the exact preference version that governed it, and changing the setting cannot rewrite past compensation.

This preference is not a payout and does not move funds today. Before launch, shared bitcoin++ payout infrastructure must maintain the approved-recipient record, verify OpenSats or any later charity, and execute the disbursement. A recipient that is missing or no longer eligible leaves funds blocked for review. Insider stores no charity banking credentials, author tax forms, or payout credentials. Neither the UI nor receipts may imply that author direction avoids income reporting or guarantees the author a charitable deduction; the result depends on the final legal/accounting structure and applicable jurisdiction.

## Insider access grants

Insider now uses the same audited access-grant model for verified commerce and policy access:

```text
insider_access_grants
  id
  person_id
  benefit                 membership | article
  publication_id          nullable; required for article access
  source_kind             commerce | manual | legacy_import |
                          btcpp_benefit | promotion
  source_reference        order item, ticket, import row, campaign, etc.
  policy_key              paid_membership | complimentary | trial |
                          substack_paid_through | ticket_bundle | contributor
  starts_at
  ends_at                  nullable
  created_by
  reason
  created_at
  revoked_at
  revoked_by
  revocation_reason
```

Grant evidence is never deleted or silently rewritten. Corrections revoke or supersede a grant with an actor, time, and reason. Require an idempotency constraint over the source and source reference so replayed commerce or bitcoin++ benefit events cannot create duplicate access.

Examples:

| Access | Source | Policy |
| --- | --- | --- |
| Stripe/OpenNode membership | `commerce` | `paid_membership` |
| Complimentary term | `manual` | `complimentary` |
| Promotional trial | `promotion` | `trial` |
| Imported paid-through Substack term | `legacy_import` | `substack_paid_through` |
| Ticket bundle | `btcpp_benefit` | `ticket_bundle` |
| Writer/contributor benefit | `btcpp_benefit` | `contributor` |
| One-time article purchase | `commerce` | article grant for one publication |

Multiple grants may overlap. Effective membership is the union of active, unrevoked grants at the current time. Expiration of one grant must not remove access supplied by another. Insider may maintain a materialized effective-status projection for fast reads, but the grants remain the auditable evidence.

## Minimal subscriber projection to btcpp.dev

Insider publishes a versioned, idempotent projection such as:

```json
{
  "person_id": "…",
  "subscriber_tier": "paid",
  "newsletter_status": "subscribed",
  "version": 42,
  "as_of": "2026-09-14T18:00:00Z"
}
```

`subscriber_tier` is `none`, `free`, or `paid`. `paid` means the person currently has paid-tier Insider access; it is not proof that money changed hands, because a trial, complimentary term, legacy paid-through import, ticket bundle, or contributor benefit may grant the same product tier. A cancel-at-period-end membership remains `paid` until its Insider grant expires. When paid-tier access expires, a person who still receives at least one stream becomes `free`; otherwise they become `none`.

`newsletter_status` is the independent coarse value `subscribed` or `not_subscribed`. It reveals whether the person currently receives at least one Insider stream but never which streams, cadence, or preferences. A paid subscriber who has disabled every email therefore projects as `subscriber_tier: paid` and `newsletter_status: not_subscribed`.

The projection deliberately omits expiry, cancellation settings, payment provider, grant source, stream selections, notification preferences, purchases, editorial entitlements, and public-profile visibility. `btcpp.dev` may show the paid/free tier privately to the account owner and deep-link to `https://insider.btcpp.dev/account`. It must not render the projection directly on `/whois`.

Insider's paywall never authorizes from this eventually consistent projection. It reads its local grants. A stale projection may delay a dashboard label but cannot grant or remove article access.

## bitcoin++ organization badges

Public profile recognition uses explicit badges issued by the Insider organization inside bitcoin++. A person independently accepts or adds an offered badge through the bitcoin++ badge interface; Insider stores and projects no separate badge-visibility flag.

The organization may offer distinct free-subscriber and paid-subscriber badges based on the projected tier. Badge issuance and acceptance are separate events, and neither membership purchase nor Substack import silently makes a badge public. `/whois` renders only accepted badges from the bitcoin++ badge system.

Badges never authorize Insider content and must not be treated as live subscription truth. The badge policy must separately define whether a badge represents current status or historical support and, consequently, when the issuing organization expires, supersedes, or revokes it after a tier change.

## Newsletter and notification boundary

Insider stores canonical stream consent, frequency, pauses, unsubscribe history, and notification preferences. It resolves and freezes each campaign audience before handing delivery work to the shared mailer. The existing bitcoin++ contact list may continue to provide reusable delivery addresses and global suppression, but it must not become the source of truth for Insider streams.

The shared mailer receives a frozen recipient snapshot or retrieves one through an authenticated, paginated Insider endpoint. It dispatches mail and reports acceptance, delivery, bounce, complaint, and estimated-open facts. Insider owns the passwordless preference URLs, subscriber-only article tokens, audience policy, and analytics presentation.

## Current implementation status

The isolated `btcpp.dev` worktree now follows the intended boundary. It stores canonical payment orders, attempts, verified settlement facts, and reconciliation evidence; transports mail; and accepts only Insider's minimal private tier/newsletter projection. It does not own Insider stream preferences, use its service entitlements as the editorial access authority, or expose payment-derived profile badges.

Insider owns local subscribers and six stream preferences, frozen audiences, signed subscriber links, commerce and policy grants, effective access, fixed-term membership/article checkout UI, receipt presentation, and the `/account` surface. OAuth imports identity, verified primary email, profile, and global roles only. The editor-only `/studio/access` desk creates complimentary, expiring trial, Substack paid-through import, bitcoin++ ticket, and contributor grants with exact provenance; exact source replays are idempotent, conflicting reuses fail, and one-way revocation preserves actor and reason. Verified commerce grants are visible there but cannot be edited or revoked administratively. Recurring checkout, current billing status, cancel-at-period-end management and durable lifecycle confirmations are implemented. See [current integration setup and limits](integrations.md) for rollout, provider verification, and unsupported card/plan changes.

## Implementation order

1. Configure and rehearse recurring Stripe checkout, cancel-at-period-end, ordered lifecycle confirmations, renewals and verified settlement in beta. Keep the recurring checkout flag off until that passes.
2. Deploy the mailer version with persisted provider IDs and signed delivery/bounce/complaint callbacks; verify background result reporting, sender authentication, unsubscribe headers and production-sized fanout.
3. Rehearse card and Lightning refunds/reversals and linked adjustment receipts against shared commerce, including manual Bitcoin payout and merchant/tax accounting.
4. Substack migration is deferred. Do not import content, consent or paid-through terms as part of this integration rollout.

Until these steps are complete, describe billing as an implemented integration foundation rather than production-ready Insider subscription management.
