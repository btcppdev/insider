# Editorial API

The Insider API lets reporters and editors work with articles, dispatches, videos
and podcasts from scripts or another editor. The base path is `/api/v1` on the
Insider host. `GET /api/v1` provides discovery; `GET /api/v1/openapi.json` serves
the OpenAPI 3.1 contract.

Subscribers can manage their own account through the [subscriber API](subscriber-api.md),
using separate scopes that do not require editorial roles.

## Authentication and release dependency

Create a personal API token in bitcoin++ at `/dashboard/settings`, or authorize an
OAuth client with the required Insider scopes. Send it as
`Authorization: Bearer <token>`. Existing identity/profile-only tokens do not
grant editorial access. Browser session cookies and demo mode do not authenticate
this API.

Every authenticated request verifies the token's scope and the person's current
roles with `BTCPP_BASE_URL/api/v1/me/insider?scope=…`. Revoking a token or removing
an editorial role takes effect on the next request. If bitcoin++ cannot verify
access, Insider fails closed with `503`. Redirects from the identity endpoint
are never followed with a credential.

**Deploy the companion bitcoin++ scope/identity changes before this Insider
release.** They add the five scopes below, their personal-token/OAuth controls,
and `GET /api/v1/me/insider`. The companion work is on branch
`codex/insider-editorial-api` in the bitcoin++ repository. The core editorial API
needs no new Insider secret or browser-login scope. The shared story board adds
Insider migration `009_story_board.sql` and reuses these same API scopes.

| Token scope | Allows |
| --- | --- |
| `insider:read` | Identity, listings, full drafts, metadata, Markdown exports, previews, readiness and delivery summaries |
| `insider:write` | Create drafts; authors/editors edit their draft/review content |
| `insider:review` | Propose changes; authors/editors submit for review, approve or discard revisions |
| `insider:schedule` | Schedule, reschedule or unschedule a post |
| `insider:analytics` | Read aggregate web/email statistics for a post |

Scopes constrain the client; roles constrain the person. Reporters can read all posts and suggest changes to other authors’ posts.
Only the original author or an editor can directly edit a draft or approve changes.
Reporters schedule only posts they author; editors (and administrators) can schedule any post. Legacy `insider-writer` assignments
still work as reporters. Contributors and readers cannot use these editorial
endpoints. New drafts are owned by the caller. Author and contributor assignment
changes remain in Studio.

A token can have any subset of these scopes. A normal editorial integration needs
`insider:read` plus its intended actions; a reporting dashboard needs read and
analytics. Editorial endpoints expose no subscriber lists, individual reader
activity, billing details or provider credentials. Separate subscriber endpoints
allow a token owner to read their own billing information and receipts.

Generated weekly digests also appear in publication listings (`kind=digest`).
They are read-only email campaign records: source, preview, delivery status, and
aggregate analytics are available, while creation, revision, and scheduling use
the editor-controlled recurring schedules at `/studio/digests`. They have no
public article URL. `kind=digest` is a listing filter, not a writable post type.

## Routes

All paths below are relative to `/api/v1`. `{id}` is the stable publication ID,
not its slug. Changes to an existing publication require `If-Match`.

| Method and path | Purpose |
| --- | --- |
| `GET /me` | Caller ID, display name, editorial role and granted scopes |
| `GET /publications` | Filtered, paginated publication summaries |
| `POST /publications` | Create a draft |
| `GET /publications/{id}` | Current Markdown, metadata and any separate pending revision |
| `PATCH /publications/{id}` | Edit draft or in-review content |
| `POST /publications/{id}/review` | Move a draft into review |
| `POST /publications/{id}/revision` | Suggest changes with an optional review note |
| `POST /publications/{id}/revision/approve` | Accept the saved proposal |
| `POST /publications/{id}/revision/discard` | Discard it, keeping current content |
| `POST /publications/{id}/schedule` | Set or confirm a future schedule |
| `POST /publications/{id}/unschedule` | Return a scheduled post to draft |
| `GET /publications/{id}/readiness` | Scheduling blockers and a Studio link |
| `GET /publications/{id}/preview` | Sanitized rendered HTML |
| `GET /publications/{id}/source.md` | Portable Markdown with metadata front matter |
| `GET /publications/{id}/deliveries` | Destination status, attempts and completion times |
| `GET /publications/{id}/analytics` | Persisted aggregate web/email counters |

### Shared story board

`/studio/board` is shared by all reporters and editors. Every post automatically
gets a card, including existing posts and new posts created through the API.
Weekly digest campaigns are excluded. Contributors and readers cannot access
these planning records.

| Method and path | Scope | Purpose |
| --- | --- | --- |
| `GET /stories` | `insider:read` | Search and filter the shared board |
| `POST /stories` | `insider:write` | Capture a pitch or assignment |
| `GET /stories/{id}` | `insider:read` | Read planning details and linked article status |
| `PATCH /stories/{id}` | `insider:write` | Edit metadata, assignment, deadline, or archive/restore |
| `POST /stories/{id}/draft` | `insider:write` | Create one linked draft from a saved pitch; send `{}` |

Writable fields are `title` (required on creation), `brief`, `notes`, `assignee`
(display name), optional `assignee_id` (person ID for tracking), `due_date`
(`YYYY-MM-DD`), `stage`, and `archived`. Clear text/date fields with `""`, not
`null`. Assigning a person without an explicit stage moves an unlinked pitch to
`assigned`; clearing the assignment returns it to `idea`. Setting `assignee`
without `assignee_id` clears the old ID. Names may be entered freely; they are
planning labels, not verified identity records or permission grants.

Unlinked cards can move between `idea` and `assigned`; Assigned requires a name.
Creating a draft retains the card's pitch, notes, deadline, and assignment, uses
the working title, and makes the authenticated caller its author. The private
pitch and notes are not copied into public article fields. Conversion is atomic:
concurrent requests create exactly one draft and keep one card. A retry after an
uncertain response should GET the card and use its existing `publication` link.

Linked cards derive their stage from the article: `draft`, `in_review`,
`scheduled`, or `published`. Use the existing publication review/scheduling API
to advance it. Changing card metadata does not change the article or its byline;
the linked `publication.title` is the current article title. Archiving only hides
the card from the active board; it does not cancel or unpublish the article.

PATCH and draft creation require the card's quoted `ETag` in `If-Match`.
Each card also includes `etag` for list clients. This version covers both planning
metadata and the linked article version; re-fetch after a `412` conflict.
The integer `version` counts planning edits only. Existing API scope verification
and role revocation apply without new bitcoin++ scopes or companion changes.

List filters: `stage`, `assignee` (exact display name, ID, or `me`), `q` (title,
pitch, notes, assignee), and `archived=false|true|all` (default `false`). Use
`limit=1..100` (default 50) and follow `data.next`; results are ordered newest
first by creation time and ID. Pagination is not a snapshot.

```json
{
  "title": "Who supplies liquidity to new Lightning nodes?",
  "brief": "Interview operators about the first month of a new node.",
  "assignee": "Reporter name",
  "due_date": "2026-12-01"
}
```

### Listings and metadata

List filters are `status` (comma-separated `draft,in_review,scheduled,published`),
`kind` (`article,post,video,podcast`), `series`, `author_id` (a person ID or `me`),
`slug`, `q` (title/subtitle/tags) and `updated_since` (inclusive RFC 3339 timestamp).
Use `limit` between 1 and 100 (default 50). Results are ordered by creation time,
newest first, with ID as the tie-breaker. Follow the opaque relative `data.next`
URL until it is empty. Listing pagination is not a snapshot; newly created posts
can be found with a fresh listing.

Summaries omit Markdown and proposed content. Fetch a post to obtain both its
current `markdown` and `pending_revision.content`. Metadata includes title,
subtitle, slug, format, series, access, tags, cover URL/alt text, authors,
contributors, media, podcast GUID, destinations, email settings, publication and
public-release times, status and timestamps. `permissions` describes role/state
permissions; the token also needs the relevant scope. `links` provides API,
Studio and Markdown-export URLs.

The current implementation filters the editorial store in memory before slicing
pages. Move filtering and pagination into database queries when the archive size
makes full-list retrieval costly. `updated_since` is a convenience filter, not
an audit log or deletion feed.

### Create and edit

Bodies must be JSON objects with `Content-Type: application/json`, at most 1 MiB.
Unknown fields are rejected. Defaults are `article`, `articles`, public access,
draft status and **web-only** distribution. The caller is the author. A slug is
generated from the title if omitted.

PATCH fields are optional. Omission leaves a field unchanged; empty strings or
arrays clear optional text/list fields. Only `media`, `publish_at`,
`email_send_at` and `public_at` accept `null` to clear a value. Markdown is
preserved verbatim and rendered on the server. The API does not accept status,
HTML, author IDs, contributor assignments, statistics or creation timestamps.

Supported series are `articles`, `last-week-in-bitcoin`, `bitcoin-core`, `deep-dives`,
`interviews`, `podcasts` and `friday-show`. `articles` is the standalone category
and has no implicit newsletter audience. Email stream names use the `insider.`
prefix, for example `insider.deep-dives`. Email delivery requires at least one
stream. Destinations must include `web`; additional supported destinations are
`email`, `nostr`, `x`, `youtube` and `podcast_rss`, subject to format/access rules.

For X, set `x_format` to `article` for a native X Article or `post` for a headline
and link post. Empty retains the legacy link-post format. For example,
`{"destinations":["web","x"],"x_format":"article"}` selects native Article
delivery at publication time. This setting is returned in publication metadata
and editorial Markdown exports, and cannot change after website publication.
Articles use the public body or the protected preview followed by the full-article
link. They require the configured X user token; they do not fall back to posts or
the legacy webhook.

Media metadata uses `url`, `mime_type`, `bytes` and `duration_seconds`. Podcast
episodes require an enclosure URL, MIME type and positive byte length; uploaded
videos require a video MIME type. Video posts may instead contain a YouTube
embed. File upload remains available in Studio.

All timestamps include a timezone, such as `2027-01-20T15:00:00-06:00` or
`2027-01-20T21:00:00Z`. Responses normalize proposed times to UTC. Only the owning
reporter or an editor can change publication, email or public-release times.

### Version conflicts and retries

GET, create and successful publication mutations return an `ETag` header, also
available as the quoted `data.version`. Send that exact ETag in `If-Match` for
every update or workflow transition. Missing versions return `428`; stale
versions return `412`. Version and ownership checks happen inside the storage
lock/transaction, so concurrent edits cannot both overwrite the same version.

After a conflict, fetch the current post and reconcile changes. Do not blindly
replace the ETag and retry. A timed-out write may already have succeeded; fetch
the post before retrying. Creation has no idempotency-key support yet: choose a
stable unique slug and look it up after an ambiguous response.

### Review and publishing behavior

A draft can be submitted for review with `POST …/review`. Suggestions use:

```json
{
  "note": "Check the wording of the opening.",
  "changes": {
    "subtitle": "An updated summary",
    "markdown": "Proposed article text."
  }
}
```

One pending revision is supported per post. It is a complete proposed snapshot,
not an append-only history or inline comment thread. The optional note is visible
in Studio. Proposed changes stay separate until approved; a second proposal or
direct PATCH returns `409` while review is pending. Read or export either version
using `?revision=current` (default) or `?revision=pending` on preview/source routes.

Scheduled and published content must be changed through this revision workflow.
Proposing changes leaves the existing publication and schedule intact: if its
scheduled time arrives first, the **current approved text** can still publish.
Unschedule it explicitly if publication must wait. Approving a scheduled
revision keeps its scheduled time. X Article previews are replaced automatically;
older private X drafts remain for manual deletion because the official API has no
draft-delete endpoint. If an edit changes the Nostr event, `nostr_approval_required`
is true and publication waits for a new signature. The editor displays a renewed
signature prompt. Signing the updated event resumes the existing schedule; if its
time has passed, it becomes eligible on the next scheduler tick. Approving a published correction updates the web content; it does not
resend email or republish existing social deliveries. Published distribution
settings are locked.

Schedule with `{"publish_at":"…"}`, optionally `email_send_at`. Use `{}` to confirm
times already saved on the draft. Publishing must be in the future; email cannot
precede web publication. Pending revisions, paywall-policy checks and service
closure can block scheduling. Nostr requires the exact final event to have been
approved through Studio/Bunker; first save content and `publish_at`, approve it,
then schedule with `{}`. The API never bypasses that approval.

`GET …/readiness` reports blockers for the current saved version and caller.
This is not a delivery guarantee: provider connectivity/configuration and later
content changes can still affect delivery. Unscheduling keeps the proposed dates
but removes the post from the publishing queue. No immediate-publish, deletion,
campaign-send or delivery-retry endpoint is exposed in V1.

### Analytics and delivery status

Analytics are limited to the story’s authors, assigned contributors and editors.
They return `web_views`, separate `paywall_previews`, `web_counted_since`,
cached X post metrics with `observed_at` and `has_refresh_error`, and
`nostr_views: null` (unavailable), plus email recipients, scheduled count,
`provider_accepted`, delivered, bounced, complained, estimated unique/total opens,
and campaign status. These are the existing persisted counters, not a live
provider query. `retrieved_at` is the response time, not a promise that each
counter was refreshed then. Open tracking is an estimate affected by image
loading and privacy proxies; web views are not unique people.

Delivery summaries expose destination, status, external reference, attempt count,
availability/completion times and `has_error`. Raw errors and payloads are omitted
because they can contain recipient data or secrets. X snapshots are refreshed
explicitly from the story’s Reach page. X impressions are not Article opens or
unique readers. YouTube metrics, revenue analytics and historical time series are
not available in this API. Daily website and email charts are available in Studio
→ Reach. See [Reach](reach.md) for counting and privacy details.

## Example

Set `INSIDER_TOKEN` from your token manager. These examples assume the companion
bitcoin++ and Insider releases have been deployed.

```sh
INSIDER_API=https://beta.btcpp.dev/api/v1

curl -sS -H "Authorization: Bearer $INSIDER_TOKEN" \
  "$INSIDER_API/publications?status=draft,in_review,scheduled&author_id=me"

curl -sS -i -X POST \
  -H "Authorization: Bearer $INSIDER_TOKEN" \
  -H "Content-Type: application/json" \
  --data '{"title":"Inside Bitcoin development","subtitle":"This week’s report","slug":"inside-bitcoin-development","markdown":"Draft text."}' \
  "$INSIDER_API/publications"
```

Copy the returned ID and ETag (including its double quotes):

```sh
INSIDER_POST_ID=returned-publication-id
INSIDER_ETAG='"returned-version"'

curl -sS -i -X POST \
  -H "Authorization: Bearer $INSIDER_TOKEN" \
  -H "If-Match: $INSIDER_ETAG" \
  "$INSIDER_API/publications/$INSIDER_POST_ID/review"
```

Each successful mutation returns a new ETag. Fetch the post before a subsequent
write if you did not retain it. Preview, source, analytics and delivery GETs
require the bearer token but no `If-Match`.

## Responses and errors

JSON responses use `{"data":…,"meta":{"request_id":"…"}}`. Errors use
`{"error":{"code":"…","message":"…"},"meta":{"request_id":"…"}}`. The request ID
also appears in `X-Request-ID`. Markdown exports return `text/markdown`. Responses
are private and `no-store`.

| Status | Meaning |
| --- | --- |
| 400 / 413 / 415 | Invalid JSON/filter, body too large, or wrong content type |
| 401 / 403 | Missing/revoked token, missing scope, or insufficient role/ownership |
| 404 / 405 | Missing resource/route or unsupported method (`Allow` header provided) |
| 409 | State conflict, duplicate slug or a scheduling blocker |
| 412 / 428 | Stale or missing version |
| 422 | Invalid publication fields |
| 429 | Token rate limit; wait at least `Retry-After` and use backoff |
| 500 / 503 | Storage failure or identity service unavailable |

There is no cross-origin browser CORS grant. Use server-side integrations or a
same-origin client; keep bearer tokens out of article content, URLs and logs.

## Next additions

- Durable revision history and an audit trail with stable reviewer identities.
- Signed webhooks for submitted, approved, scheduled, published and failed-delivery events.
- Idempotency keys for draft creation and mutation receipts.
- Media uploads and contributor assignment management through scoped endpoints.
- Date-range analytics and publication-level comparisons, with documented freshness.
- Assigned-contributor API access once its narrower editing/review workflow is exposed.

## Draft suggestions, comments and writing history

Studio's **Edit / Suggest edits** buttons keep review proposals separate from an
in-progress draft. Reviewers suggest only; authors/editors can choose either mode.
The store and API enforce the same boundary. Direct PATCH requests by reviewers
return `403 suggestion_required`; use the reviews endpoint to submit changes.
**My changes** compares unsaved writing with the saved draft. The editor's comment
panel saves comments, replies, and thread resolutions without navigating away or
replacing unsaved writing. Select text and choose **Comment** to attach a passage;
Cmd/Ctrl+Alt+M opens a comment and Cmd/Ctrl+Enter sends it. Resolved threads stay
under **Resolved**. **Suggestions** opens the first pending proposal with visible
**Accept** and **Decline** actions; earlier versions remain under **History**.
The original author or an editor
can apply/decline proposals and restore earlier writing as a new version. The
suggestion author can update or withdraw their own proposal. Assigned contributors
can participate in Studio; API access still requires a reporter/editor role.

- `GET /api/v1/publications/{id}/reviews` (`insider:read`) returns `versions`,
  `suggestions`, and `comments` inside `data`.
- `POST /api/v1/publications/{id}/reviews` (`insider:review`) executes an action and
  returns `data.publication_version` and `data.review`.

Example proposal, using the publication's current `updated_at`:

```json
{
  "action": "suggest",
  "publication_version": "2026-12-01T15:00:00Z",
  "content": {
    "title": "A clearer headline",
    "subtitle": "The proposed subtitle",
    "markdown": "The complete proposed story."
  },
  "note": "Clarified the opening and added a source."
}
```

| Action | Required fields and rules |
| --- | --- |
| `suggest` | `publication_version`, complete `content`; optional `note` |
| `update_suggestion` | Suggestion `id`, current suggestion `version`, complete `content`; author only |
| `rebase_suggestion` | Same as update, plus current `publication_version`; explicitly compares the supplied proposal against the current draft |
| `accept` | Suggestion `id`, current suggestion `version`, current `publication_version`; original author/editor only |
| `reject` | Suggestion `id` and current suggestion `version`; original author/editor only |
| `withdraw` | Suggestion `id` and current suggestion `version`; suggestion author only |
| `restore` | Historical version `id` and current `publication_version`; original author/editor only |
| `comment` | `body`; optionally `suggestion_id`, `field` (`title`, `subtitle`, `markdown`), and an exact `quote`; replies use the root comment's `thread_id` |
| `resolve` / `reopen` | Root comment `id`; thread author or original author/editor only |

Suggestions/comments do not change the publication's `updated_at`. Acceptance
merges changes to separate lines and refuses overlapping edits with `409
review_conflict`; stale publication/suggestion versions return `412`. Preserve the
reviewer's proposed content when resolving conflicts. Rebase is explicit and
should follow an inspection of the current draft, since it changes the comparison
base. Suggestions and restores apply to draft, review, and scheduled posts without
a pending full revision; acceptance still requires original-author/editor approval.
Applying a scheduled suggestion preserves its time, refreshes the X preview, and
requires renewed Nostr approval if the signed event changes. Published posts use
the full revision workflow.
Reviewers cannot modify another person’s pending revision, including older
revisions without a recorded owner ID.

The API permission flags `edit_draft`, `review`, and `approve_revision` identify
original-author/editor actions; `suggest` identifies review access.

Writing history covers headline, subtitle and Markdown. Each save/apply/restore
records its actor and timestamp; applying a suggestion links to its reviewer.
Restores preserve authors, URL, access and distribution settings. History begins
with the first save or suggestion after this feature is installed; earlier versions
cannot be reconstructed. All review/history data stays behind editorial access.

## Reusable newsletter templates

In **Studio → Templates**, save a recurring newsletter structure, then choose
**New issue** each week. An existing article's **Settings & publishing → Save as a
reusable template** also captures its current unsaved writing and newsletter
settings. Placeholders such as `[date]` are ordinary editable text. Starting an
issue creates an unscheduled draft; it does not send email or set a recurring timer.

| Endpoint | Scope | Behavior |
| --- | --- | --- |
| `GET /api/v1/templates` | `insider:read` | List shared templates, including archived templates |
| `GET /api/v1/templates/{id}` | `insider:read` | Read a template and its integer `version` |
| `POST /api/v1/templates` | `insider:write` | Create with `name`, optional `description`, and `content` |
| `PATCH /api/v1/templates/{id}` | `insider:write` | Owner/editor updates with current `version`; use `archived: true` to archive |
| `POST /api/v1/templates/{id}/draft` | `insider:write` | Any reporter/editor starts a fresh issue from an active template |

Template `content` contains `title`, `subtitle`, `markdown`, `kind` (`article` or
`post`), `series`, `access`, `access_reason`, `tags`, `cover_url`, `cover_alt`,
`destinations`, `x_format`, `email_streams`, `email_subject`, and `email_preview`.
PATCH retains omitted top-level fields; supplying `content` replaces all content
defaults. A stale template version returns `412`. New drafts belong to the caller
and receive their own ID and URL. Schedules, media attachments, grants, signatures,
review history and delivery history are never copied.

Persistence uses migrations `012_publication_templates.sql` and
`013_draft_review.sql`. Both features reuse existing editorial API scopes.

## Podcast publishing

[Podcast API and setup](podcasts.md#api) cover show settings, episode inventory,
feed checks, and the `podcast` metadata object on publications. The new routes use
existing read/write scopes; only editors can change show settings.
