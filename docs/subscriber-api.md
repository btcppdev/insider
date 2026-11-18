# Subscriber API

Subscribers can view their own membership, cancel renewal, manage email choices
and read receipts through Insider's `/api/v1` API. These endpoints do not require
an editorial role. They share the authentication and error envelope described in
[the editorial API guide](editorial-api.md). The combined OpenAPI contract is
available at `/api/v1/openapi.json`.

## Authentication

Create a bitcoin++ personal API token or OAuth grant with:

| Scope | Permission |
| --- | --- |
| `insider:subscriber:read` | Read your subscription, email preferences and payment receipts |
| `insider:subscriber:write` | Cancel your renewal and change your email preferences |

Send `Authorization: Bearer <token>`. Read and write are independent; integrations
usually need both. Editorial scopes do not grant these permissions, and subscriber
scopes do not grant draft access. Tokens and current account availability are
verified on each request. Browser cookies alone cannot authenticate the API.

Every resource belongs to the token owner. There is no person/email selector,
and these endpoints reject query parameters. Even an editor cannot use them to
manage somebody else's account. The API does not provision an account, link an
email address or subscribe anybody merely because they requested a token.

**Release dependency:** deploy the two additional scopes, token/OAuth controls
and identity-endpoint allowlist in bitcoin++ before deploying this Insider
release. They extend the earlier companion branch `codex/insider-editorial-api`.
No new database migration or shared secret is needed.

## Subscription

`GET /api/v1/me/subscription` requires the read scope and returns:

- `account_id`, `as_of` and `tier` (`none`, `free` or `paid`). Paid means current
  membership-tier access; that can include a trial or complimentary grant.
- `access.active`, `access.ends_at`, `access.paid_through`, `access.basis` and
  `access.plans`. Access expiry includes adjoining grants without bridging gaps.
  Paid-through includes only the current continuous paid/imported paid term.
  A complimentary extension cannot inflate that date.
- `access.plans` contains monthly/annual terms identified from receipts matching
  currently active paid grants. It is empty when there is no active paid term or
  its product is unknown; legacy/trial/complimentary grants need not have a plan.
- `billing_availability`: `available`, `none`, `not_configured` or `unavailable`.
  A billing outage is explicitly different from having no recurring subscription.
- When available, `billing` contains the recurring plan, state, billing period
  end, cancellation-at-period-end flag, anticipated renewal date, `can_cancel`
  and the reviewed cancellation fields.

A null `access.ends_at` with active access means no scheduled expiry. With
inactive access it means no current access interval. Null `paid_through` means
there is no current paid interval; historical payment dates remain in receipts.
`billing.renews_at` is populated for an active automatically renewing subscription
and is not a promise that the next charge will succeed.

Reading access comes from Insider's verified grants. Recurring billing state
comes from shared commerce and can differ while settlement is being processed.
The local access summary remains available during a billing outage. No reading
access is inferred from a cancellation or a browser checkout redirect.

## Cancel renewal

`POST /api/v1/me/subscription/cancel` requires the write scope.

First GET the subscription and review `billing.cancellation`. Send that object
unchanged as JSON with an `Idempotency-Key` containing a fresh UUID:

```json
{
  "checkout_id": "the-UUID-from-the-subscription-response",
  "product_code": "insider.membership.monthly",
  "revision": 4,
  "period_end": "2027-01-20T21:00:00Z"
}
```

The period must retain the exact second returned by GET. No `person_id` is
accepted. Shared commerce checks the authenticated account, checkout, reviewed
revision and period, then durably records the request before contacting the
provider. This operation cancels renewal; it does not revoke already-paid access,
issue refunds, change a plan or modify email preferences.

Responses contain `request_id`, `state`, `confirmed`, `retryable` and
`support_required`:

| Response | Meaning |
| --- | --- |
| 200, `confirmed` | Billing confirmed cancellation |
| 202, `pending` | Request recorded; retry the identical instruction and key |
| 200, `review` | Confirmation requires support; `confirmed` remains false |
| 409 | The reviewed instruction changed or the key conflicts |
| 503, `cancellation_unconfirmed` | Outcome is uncertain; retry with the identical body and key |

Never generate a new key just because a request timed out. An exact retry can
recover an already completed cancellation. After a 409, retrieve and review the
current subscription before issuing a genuinely new instruction. A foreign
checkout receives 404. Subscription GET and cancellation make live calls to the
existing billing service; no provider credential is exposed.

## Email preferences

`GET /api/v1/me/preferences` requires read; `PATCH` requires write.

GET returns six streams with IDs, labels, status, delivery mode and
`allows_digest`, plus `paused_until`, `paused` and `version`. It also returns an
`ETag`. Send that exact ETag in `If-Match` on PATCH. The existing linked subscriber
record must exist; otherwise the response is 404. Use Insider's account/signup
flow to establish it. No email address is returned or accepted by these endpoints.

PATCH changes only the explicitly supplied choices:

```json
{
  "streams": [
    {
      "id": "insider.deep-dives",
      "subscribed": true,
      "delivery_mode": "weekly_digest"
    },
    {
      "id": "insider.interviews",
      "subscribed": false
    }
  ]
}
```

Either `subscribed` or `delivery_mode` is required for each unique stream.
Supported delivery modes are `as_published` and `weekly_digest`; a digest can be
chosen only where `allows_digest` is true. Changing frequency alone never opts
someone in. Other streams and the existing pause remain unchanged.

`as_published` is labeled **Each new post** in reader preferences: one email per
post at its configured email time. `weekly_digest` collects eligible posts into
one roundup per stream, on the recurring schedule configured by an editor at
`/studio/digests`. Empty weeks are skipped.

Pause email with `{"paused_until":"2027-01-20T21:00:00Z"}`, using a future time
within one year, or resume with `{"paused_until":null}`. This pauses newsletter
delivery, not paid membership or billing. Turn off all streams with
`{"unsubscribe_all":true}`; it clears the pause and cannot be combined with other
changes. This explicitly opts out of all six streams, including never-selected
ones, so a later directory import cannot restore an older central subscription.

Missing versions return 428; stale versions return 412. The store rechecks
ownership and the version under a lock/transaction, including changes made from
the website or synchronized email directory. After a conflict or uncertain
response, GET current preferences before deciding on another change. Do not
blindly retry an opt-in with a newly fetched version.

Preference changes use the existing consent records, directory synchronization
outbox and queued-mail suppression workflow. The response confirms local
persistence; downstream synchronization is asynchronous. A message already being
delivered cannot be recalled. Billing status, membership access and transactional
receipts are unaffected by newsletter preferences.

## Receipts

`GET /api/v1/me/receipts` requires read and returns `data.items` for the token
owner, newest payment first. The list includes:

- Receipt ID/number, product, description, merchant, payment method and currency.
- Integer amount, tax, refunded and net-paid cents; Bitcoin settlement sats where known.
- Payment time, access end and adjustment amounts, dates and reasons.
- A browser link to the account's printable receipt, which requires browser login.

Buyer email and internal/provider references are omitted. No selector allows
another account's receipts. An account with no receipts gets an empty list.
This endpoint currently returns the full account history without pagination.
It does not create payments, issue refunds or change billing information.

## Example

Set `INSIDER_TOKEN` through your token manager.

```sh
INSIDER_API=https://beta.btcpp.dev/api/v1

curl -sS -H "Authorization: Bearer $INSIDER_TOKEN" \
  "$INSIDER_API/me/subscription"

curl -sS -i -H "Authorization: Bearer $INSIDER_TOKEN" \
  "$INSIDER_API/me/preferences"
```

Copy the preferences ETag, including its double quotes:

```sh
INSIDER_PREF_ETAG='"returned-version"'

curl -sS -i -X PATCH \
  -H "Authorization: Bearer $INSIDER_TOKEN" \
  -H "Content-Type: application/json" \
  -H "If-Match: $INSIDER_PREF_ETAG" \
  --data '{"unsubscribe_all":true}' \
  "$INSIDER_API/me/preferences"
```

JSON bodies are limited to 1 MiB and unknown fields are rejected. All responses
are private and `no-store` and contain a request ID. The [shared API error
reference](editorial-api.md#responses-and-errors) also applies. Plan switching,
payment-method updates, checkout creation and cancellation reversal are outside
this version.
