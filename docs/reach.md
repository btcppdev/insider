# Publication reach

Studio → **Reach** (`/studio/reach`) shows aggregate totals and a row for each
published story. Authors and assigned contributors see their own work; editors
see all published work and can filter by author/contributor or headline. A
story's Reach page is linked from the editor and the report table. The editorial
analytics API uses the same access boundary.

## Daily charts

The overview and every story's Reach page include daily bar charts with 7-, 30-
and 90-day ranges (30 by default, including today). Direct metric buttons switch
between full article views, paywall previews and email opens. Date and metric
changes preserve the author and title filters. Hover, tap or use arrow keys on a
bar to read its count; a daily table offers the same figures without a chart.

Days use UTC midnight boundaries. Today is partial; days without recorded events
show zero. These are recorded counts, not evidence of no activity before tracking
was enabled. Lifetime totals and X snapshots are explicitly separate from the
selected period. Daily email opens include repeats and come only from dated open
events; undated provider aggregates cannot be distributed across days.

Migration `027_daily_reach.sql` adds one row per article/day for website views and
previews. Those counts are incremented in the same transaction as the lifetime
counter and beacon receipt, so retries cannot inflate the bars. Receipt cleanup
does not delete chart history. The table stores no visitor identifiers. Existing
dated email events can populate their historical bars; historical website totals
cannot be backfilled. X's current snapshots are not daily impression counts, so
they are not plotted as if they were.

## Website views

Migration `026_article_reach.sql` adds aggregate preview/X counters and a small
table of expiring request receipts. Full article views increment the existing
`web_views` metric. A page sends one beacon after one second of visible time;
paywall previews have a separate counter. Reloads are additional page views,
not additional unique readers. Counts start after deployment, including for
imported articles; historical views cannot be reconstructed.

The new counter creates no visitor cookie, persistent browser identifier,
account link, IP hash, user-agent record, referrer or cross-site journey. The
browser sends its beacon without credentials or a referrer. A signed token binds
a random page nonce to the article and the full/preview representation for ten
minutes. Only a same-origin POST can redeem it. The receipt expires after twenty
minutes, and a ten-minute scheduler sweep deletes expired receipts. Duplicate
beacons cannot increment either counter twice, including across app instances.
The receipt table contains only nonce and expiry; it cannot identify readers.

Editorial sessions, detectable bots, DNT and GPC are excluded. Blocked JavaScript,
rapid exits and tracking protections can undercount; deliberate automated traffic
can still inflate an anonymous counter. These are page-view estimates, not unique
people or proof that someone finished reading. Existing conversion-funnel and
email-tracking systems remain separate; this feature does not join their events
to website views.

## Email

Email counts reuse the existing campaign and open-pixel aggregates. Estimated
open rate is distinct tracked message opens divided by provider-accepted sends
minus known bounces. A missing/zero denominator displays an em dash. It is not
treated as a zero-percent open rate. The report also exposes repeat opens and
send/bounce totals. Mail privacy proxies can inflate opens, blocked images can
hide them, and forwarded emails are not identifiable people.

Only direct sends of a story are attributed to that story. Opening a weekly
digest does not count as opening every article linked inside it. No recipient
lists, tokens, user agents or per-reader records are returned by Reach.

## X

On a story's Reach page, **Refresh X counts** reads
`GET https://api.x.com/2/tweets/{post_id}?tweet.fields=public_metrics` using the
existing connected publication account, or its configured legacy user token.
Publishing an X Article returns a `post_id`, which is already saved on the
delivery; draft `article_id` values are never used for metrics.

Only published X deliveries qualify. Counts are stored as snapshots and each
post can be refreshed at most once an hour, enforced in the database. Viewing a
report does not poll X. This avoids background API reads and makes the existing
app's API access limits explicit. The report records impressions, likes,
reposts, replies and quotes, and displays the observation timestamp. Missing
impressions remain unavailable, not zero; a failed refresh preserves the last
successful snapshot and a generic error state. Raw provider responses, errors,
and credentials are never persisted or shown. New post IDs invalidate old
snapshots when refreshed.

X impressions are appearances of the post on screens, not unique people or
opens/completed reads of the Article body. Access depends on the app's current
API entitlement. Reference: [X metrics](https://docs.x.com/x-api/fundamentals/metrics)
and [Article publishing](https://docs.x.com/x-api/articles/introduction).

## Nostr and combined reach

Nostr does not provide a reliable network-wide view count. Relay acknowledgments,
event counts, reactions, reposts and zaps must not be presented as article views.
Reach explicitly displays Nostr views as unavailable. See
[NIP-23](https://github.com/nostr-protocol/nips/blob/master/23.md) and
[NIP-45](https://github.com/nostr-protocol/nips/blob/master/45.md).

The report keeps channel totals separate. Website views, email opens and X
impressions overlap and measure different actions; adding them does not establish
unique audience reach. No identity matching across channels is attempted.
