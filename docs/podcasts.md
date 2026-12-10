# Podcast publishing

Implemented locally; this checkpoint has not been deployed or submitted to directories.

## Studio

Reporters and editors use `/studio/podcasts` to see drafts, scheduled episodes,
public feed entries, and protected episodes. **New episode** opens the regular
editor with podcast defaults. Drafts can be saved before the audio is ready.
**Upload episode audio** accepts an MP3 or M4A, fills the URL/type/size, and reads
duration from the local file when the browser supports its codec. Save afterwards.
The editor also supports full/trailer/bonus type, season and episode numbers, and
an explicit-content flag. These fields are retained in portable Markdown and the API.

Scheduling and publishing require complete audio metadata. They use the existing
publication calendar, owner/editor permissions, and transactional publication
workflow. Reviewers still submit suggestions; they cannot change the canonical
episode or schedule it. Once published, an episode's GUID and publication kind cannot
be changed through editorial saves. Title, notes, and slug edits retain its GUID.

Public published episodes automatically appear in `/podcast/feed.xml`; drafts,
future releases, and protected episodes are excluded. A timed public release adds
an episode when its access becomes public. The RSS record means **in our feed**,
not confirmed delivery to Apple or Spotify. Their refresh timing is external.

## Show and directories

Editors manage show title, description, publisher, public contact name/email,
language, category, ordering, explicit flag, artwork, and directory links. Settings
are persisted with optimistic version checks in migration `014_podcast_workflow.sql`.
No new deployment secrets are needed. The default show cover is an opaque
1400-square JPEG at `/podcast/artwork.jpg`, rendered from existing Insider artwork.
Custom covers must be public JPG/PNG files, 1400–3000 pixels square, without alpha.

**Run feed checks** checks saved show metadata, at least one public episode,
duplicate GUID/audio URLs, artwork format/dimensions, public audio HEAD responses,
MIME type, file size, and actual HTTP byte-range support. Requests are bounded and
use the existing transport that resolves and pins only public IP addresses.
GET requests do not probe remote hosts. Passing checks does not assert directory
approval; saved Apple/Spotify links are explicitly labels for saved listings.

Before submission:

1. Deploy and choose the lasting public feed origin. Do not submit a disposable
   preview feed or invent a replacement GUID for an existing episode.
2. The public contact email defaults to `insider@btcpp.dev`, as confirmed by the
   team. It is included in the feed and Spotify sends its ownership code there.
   Editors can change it in show settings.
3. Publish a real public episode or trailer and run feed checks.
4. Add the feed in [Apple Podcasts Connect](https://podcastsconnect.apple.com/),
   validate it, and submit for review. If the show exists, update that show's feed.
5. In [Spotify for Creators](https://creators.spotify.com/), choose **Find an
   existing show → Somewhere else**, enter the feed, and verify ownership.
6. Save approved show URLs in Studio; they become listening links on `/podcasts`.
   Confirm the first episode plays and seeks in both apps.

This workflow distributes audio podcasts through RSS. It does not upload Spotify
video episodes, create directory accounts, or provide paid subscriber RSS feeds.

References: [Apple RSS requirements](https://podcasters.apple.com/support/823-podcast-requirements),
[Apple cover requirements](https://podcasters.apple.com/support/5514-show-cover-template),
[Spotify claiming and verification](https://support.spotify.com/us/creators/article/claiming-your-podcast-on-spotify-for-creators/).

## API

- `GET /api/v1/podcast` — show settings, episode inventory, and structural checks;
  reporter/editor with `insider:read`.
- `PATCH /api/v1/podcast` — editor with `insider:write`; send
  `{"version": 0, "show": {...}}` with the complete editable show settings.
  Version conflicts return 409. Empty artwork selects the built-in JPEG.
- `POST /api/v1/podcast/check` — reporter/editor with `insider:read`; adds public
  hosting probes. `ready_for_submission` only becomes true when all checks pass.
- Existing publication routes create/edit/review/schedule episodes using
  `kind: "podcast"`, `media`, `podcast_guid`, and
  `podcast: {"type":"full","episode":1,"season":1,"explicit":false}`.
  The `podcast` object replaces the entire episode-metadata object when supplied.
  Missing media is allowed in draft/review, and rejected on scheduling/publication.

One show currently owns this feed; series do not create additional directory feeds.

## Local verification

The full Go suite, including PostgreSQL integration tests, and `go vet ./...` pass.
Browser checks covered creating a draft without audio, MP3 upload and automatic
duration, saving episode metadata, scheduling, local publication, RSS output,
show settings, directory links, and a playable episode page. The Podcasts desk
and public pages fit 320px and 390px mobile widths without horizontal overflow.
A local audio range request returned 206 with the expected byte count.

Use a fresh database for a full PostgreSQL run: some older integration tests use
the default schema and can leave audience fixtures that affect a repeated run.
All browser publishing checks used synthetic local data with external delivery
workers disabled. Directory submission and playback in Apple/Spotify remain
post-deployment acceptance checks.
