# Substack import

The importer validates a ZIP, extracted directory, or subscriber CSV offline. It
never loads `.env`, starts workers, sends mail, signs events, or posts to social
networks. Source files remain unchanged. Reports are atomic, private (`0600`), and
contain counts and source identifiers rather than subscriber addresses or bodies.
Keep exports, mappings, reports and database backups in ignored `target/`.

## Beta import checkpoint — December 16, 2026

The reviewed import is applied on `beta.btcpp.dev`, running commit `3b0082c`:

- 192 published text articles retain their original slugs, publication dates,
  access settings and recovered bylines. The hackathon retrospective is credited
  to Alex Lewin, as confirmed by the publisher.
- 681 reader records were imported. September newsletter choices were reused
  for matching readers; the 34 readers without a match remain unselected.
- 13 legacy membership terms retain their exported expiry dates. Terms belonging
  to readers without a verified linked identity wait for that identity to be
  confirmed. Recurring billing has not been transferred.
- Archive images were copied to owned media storage and verified. A subsequent
  artwork update assigned the first embedded image as the header for 182
  articles, preserving the images in their bodies. The other 10 articles had no
  embedded image. Article headers were checked on desktop and mobile, and the
  homepage thumbnails were verified.

The import did not send newsletters or publish to social networks. The artwork
update changed only cover URLs, alt text and edit timestamps; it was rehearsed
with a rollback, backed up, then applied with checks for concurrent edits and
unrelated field changes. These are database changes, separate from a code deploy.
Private import reports, source mappings and the artwork review receipt remain
outside Git.

The reader view now omits the first embedded image when its URL exactly matches
the header and belongs to the imported `/insider/substack/archive/` asset
namespace. Captions, credits and all later images remain visible. The stored
Markdown, source download, digest and publishing snapshots remain unchanged;
this presentation cleanup takes effect on code deployment without a data rewrite.

Still deferred: 59 published podcast episodes and 12 drafts. Before switching
away from Substack, verify member sign-in/access, newsletter delivery and
unsubscribe flows, podcast media and original GUIDs, billing, and the final
domain/feed cutover.

## Validate an export

```sh
go build -o target/substack-import ./cmd/substack-import
./target/substack-import -source /path/to/export.zip \
  -config target/substack-mappings.json -as-of 2026-12-16T13:26:37Z \
  -report target/substack-validation.json
```

A successful source validation does not mean the database has been reconciled.
Read `blocking`, `issues`, and `plan_digest` alongside the counts. Exit codes are
0 for success, 2 for source blockers, and 1 for a command/database error.

## Review mappings

The optional JSON config uses `SubstackImportConfig`:

- `phase: "published-articles"` selects published text articles; podcasts and
  drafts are deferred. Apply currently supports only already-published articles.
- `post_metadata` maps numeric source IDs to recovered `bylines`, `source_url`,
  section and optional explicit series. Keep the original public source evidence.
- `authors` maps Substack IDs, handles or names to verified bitcoin++ authors.
  Preserve original display names. An unlinked historical credit may instead use
  `{"Name":"Original writer","LegacyID":"substack:handle",
  "ProfileURL":"https://substack.com/@handle"}`. The profile URL is optional.
  Historical credits grant no account permissions; tips are disabled until every
  author has a linked account. Do not assign the publication owner's identity to
  an uncredited guest. `default_author` exists only for intentionally reviewed
  single-author archives.
- `deferred_posts` maps numeric IDs to explicit review reasons. These appear as
  warnings in the report and remain eligible for a later import.
- `sections` maps source section names to Insider series. General text articles
  default to `articles`, with no implicit email stream.
- `subscriber_streams` maps stable source IDs to exact stream lists. Use `[]`
  for unknown preferences. Missing mappings block the import. Exports without
  subscriber IDs use `email-` plus the first 32 hex characters of SHA-256 of the
  trimmed, lowercased email address. A global `streams` list is available only
  when it accurately represents every reader's reviewed choices.
- `subscriber_sections` retains the original section names as audit evidence,
  including sections without an equivalent Insider newsletter.
- `subscriber_plan_overrides` supplies a reviewed plan and a required reason for
  otherwise unrecognized active terms. Preserve the fresh export's exact expiry.
- `asset_urls` maps exact original image URLs to verified owned HTTPS copies.
  Images and matching full-size image links are rewritten before HTML-to-Markdown
  conversion. Validation and apply do not fetch or upload assets; transfer and
  verify them separately first.
- Podcast GUID/enclosure mappings (`episodes`) support inventory and validation;
  podcast apply is deferred. Do not manufacture feed GUIDs.

`subscriber_people` may describe identities in a source-only report, but database
apply rejects operator-asserted reader identities. Membership claims require the
existing trusted OAuth or verified-email directory linking flow.

## Rehearse, then apply

First take a private database backup and restore it into an isolated local
PostgreSQL database. Do not run application workers against the rehearsal copy.
Set `INSIDER_DATABASE_URL` through a private environment. Neither database mode
loads service credentials automatically.

```sh
./target/substack-import -source /path/to/export.zip \
  -config target/substack-mappings.json -as-of 2026-12-16T13:26:37Z \
  -reconcile -actor OPERATOR -report target/substack-reconcile.json
```

Reconciliation runs the real writes and database constraints in one transaction,
then rolls back. The target must have current migrations. Optional `-migrate`
applies schema migrations **before** reconciliation; those DDL changes persist
and are not part of the rolled-back import transaction. Use it on the isolated
copy; deploy current application migrations before importing into production.

Check article content, authors, access, original slugs/timestamps, existing reader
preferences, paid-term counts, and delivery queues on a committed local rehearsal.
An exact repeat must report only replayed records. After reviewing the result,
apply against the intended database with the same source, config and `-as-of`:

```sh
./target/substack-import -source /path/to/export.zip \
  -config target/substack-mappings.json -as-of 2026-12-16T13:26:37Z \
  -apply -reviewed-plan DIGEST_FROM_REPORT -actor OPERATOR \
  -report target/substack-applied.json
```

Apply commits all selected records atomically. An existing slug without a matching
import receipt is a conflict, never an overwrite. Identical receipts make retries
no-ops; changed source content requires explicit reconciliation. Later edits,
opt-outs and erased contacts are preserved on replay. If connectivity fails during
commit, inspect receipts before retrying; do not assume the commit rolled back.

New readers receive only the reviewed choices. Existing Insider preferences and
pauses remain untouched. Importing articles clears scheduling/email fields and
uses only the web destination; historical content creates no delivery jobs.
Imported choices may include readers in future newsletter audiences.

Paid and complimentary terms are recorded separately from payment transactions.
Existing verified readers receive access through the exact exported paid-through
date; unlinked readers retain pending terms until verified identity linking.
Expired terms grant no access. This does not transfer recurring billing or change
Substack subscriptions.

## Supported source variants

Subscriber files may be named `subscribers.csv`, `email_list.csv`, `emails.csv`,
`subscriber-export-*.csv`, or `email_list.<publication>.csv`. Ambiguous matching
lists block validation. A subscriber-only run reports missing posts.

Full exports use `<numeric-id>.<original-slug>` post IDs and matching HTML files.
The numeric ID, original slug and publication timestamp are retained. Duplicate
IDs, ambiguous files and conflicting slugs block validation.

`email_disabled` controls newsletter consent; `active_subscription` is a billing
flag and never an email opt-in. `monthly`, `yearly`, `comp` and `expiry` supply
membership terms. Unknown active plans, missing paid-through dates and `Never`
expirations need review. Use a fresh export: old expirations cannot prove later
renewals or cancellations. Reuse older section choices only with publisher
approval, matched to the fresh reader list, and retain the evidence.
