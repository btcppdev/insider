# Gift reads

Paid members receive 21 included gift reads per month. Readers can also purchase
additional reads for a specific article.

The paywall and member-article sharing controls link to **Share this article** at
`/p/{slug}/share`. A buyer can choose 5, 10, 25, or 1–1,000 custom gift reads at
$2.10 each. An additional $2.10 unlock for the buyer is optional and is omitted
when the buyer already has access. Members can buy gifts without buying their own
article access again.

Each buyer/article pair has one shareable link. Additional purchases increase its
remaining inventory, so links already posted to group chats or social media keep
working. `/account` lists the buyer's gift links; `/account/gifts/{id}` shows the
remaining and claimed counts, copy/share controls, and the top-up form. Recipient
identities are not exposed to the buyer.

On a member article, the sidebar sharing widget offers gift reads instead of a
regular preview link. A signed-in buyer sees their own remaining paid inventory
and can copy the reusable gift URL directly, or buy more. Unpaid checkouts never
appear as usable reads. Exhausted/refunded links show no copy action. This uses
the article's access level, so members also see the gifting controls. Once the
article is public, the widget uses ordinary sharing. Viewing the article neither
creates a gift link nor consumes inventory; personalized responses are private
and never cached.

## Included membership reads

Active paid monthly and yearly memberships include **21 gift reads per calendar
month**, shared across every article. The period resets at 00:00 UTC on the first;
unused reads do not roll over. Imported paid-through Substack memberships also
qualify. Free accounts, trials, complimentary access, and ticket/contributor
benefits do not grant an allowance.

The article share box shows the remaining allowance and **Copy gift link**.
`POST /p/{slug}/gifts/link` authenticates the member and checks CSRF before creating
or returning the existing owner/article link. Copying or previewing it spends
nothing. Without JavaScript the form opens the share page with the link instead.
`/account#gift-reads` shows monthly usage and per-article claim counts; purchased
inventory is displayed separately. No recipient identity is shown to the sender.

Claims use the owner's current month's allowance first, then that article's paid
inventory. Existing links become usable again at the monthly reset while paid
membership is active. After membership expiry or revocation, new claims can only
use purchased inventory. Previously claimed article access remains available.
Renewal cancellation alone does not end the paid-through benefit.

Migration `031_member_gift_reads.sql` records included claims separately from
payment events, with 21 uniquely numbered slots per owner/month. PostgreSQL locks
both accounts in a stable order before checking eligibility and granting access,
so claims across different articles cannot overspend the allowance or duplicate
recipient access. Included gifts use `btcpp_benefit / member_gift` access grants;
they create no commerce payment, receipt, or open-access funding contribution.
No companion payment API change or monthly reset job is needed.

## Claiming

- `GET /g/{id}/{token}` shows article metadata and remaining reads. It never grants
  access or consumes a credit, including when fetched for a social preview.
- The URL contains an HMAC scoped to the gift link, signed with
  `INSIDER_TRACKING_SECRET`. Keep that secret stable across releases. Gift pages
  use `noindex`, private/no-store caching, and a no-referrer policy.
- `POST /g/{id}/{token}/claim` requires a signed-in bitcoin++ account and CSRF
  validation. One read becomes a durable article access grant for that account.
- Active membership, existing article access, and articles already open to the
  public use no gift credits. Repeated claims do not consume additional reads.
- PostgreSQL locks the recipient account and gift link before checking access
  and allocating inventory. Claims across two different links also serialize for
  the same recipient. Memory storage implements the same behavior under its lock.
- Exhausted links show the article preview/purchase route. Top-ups reactivate
  availability on the same link. Closed services and deleted recipient accounts
  cannot claim new access. Claiming never subscribes a recipient to email.

## Commerce contract

`POST /p/{slug}/gifts/checkout` requests product `insider.article.gifts` from
bitcoin++ shared commerce, with:

- `resource_id`: article ID;
- `gift_link_id`: the buyer's saved link ID;
- `gift_quantity`: 1–1,000 recipient reads;
- `gift_include_buyer`: whether the payment includes one additional buyer unlock;
- `amount_cents`: `(gift_quantity + buyer_unlock) * 210`, recomputed server-side;
- `contribution_publication_id`: the same article ID when it has an eligible
  public-opening campaign at checkout.

The companion adapter validates the price and quantity and freezes the gift
fields in its immutable fulfillment snapshot. Both Stripe and OpenNode settlement
and refund delivery preserve these fields. Insider verifies fulfillment
authentication, owner/article/link binding, quantity, subtotal, and replay
identity. A checkout return URL grants no access or credits.

Gift settlements are append-only. Exact retries are idempotent; conflicting
payment evidence is rejected. Optional buyer access and gift inventory are stored
together. Eligible settled amounts, excluding tax, count toward public opening
once per purchase, under the buyer's anonymous contribution. Gift redemptions do
not add funding a second time. Funding, branded receipts, and transactional email
enqueueing are independently idempotent so a delivery retry completes interrupted
fulfillment without duplicating reads or receipts.

A reviewed refund removes the unclaimed inventory from that purchase. `retain`
keeps existing recipient and buyer grants; `revoke` revokes grants sourced from
that purchase. Other top-ups remain available. Funding is adjusted for the
refunded share of the subtotal; articles already made public remain public.
Existing receipt adjustment handling records the refund.

## Installation and verification

Insider migration `010_gift_reads.sql` creates gift links, immutable payment events,
and immutable claim records. The bitcoin++ companion adds its gift checkout and
fulfillment adapter plus migration `168_insider_gift_reads.sql` for the product's
legal-policy registration.

Gift checkout honors the existing `INSIDER_LEGACY_CHECKOUT_DISABLED` gate. The
beta currently disables one-time checkout adapters pending integration with
shared tax quotes; this feature does not bypass that gate or enable sales.

The gift tests cover simultaneous claims, duplicate settlements, conflicting
replays, top-ups, existing access, closure/deletion, refunds, protected content,
CSRF/ownership, tax-exclusive funding, and receipts. Store cases run against both
memory and PostgreSQL when `INSIDER_TEST_DATABASE_URL` is set. The companion tests
also exercise quote creation and verified settlement against a migrated local
billing database.
