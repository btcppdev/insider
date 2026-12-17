# Insider visual system: cryptographic modernism

Insider should feel like a serious independent journal whose native medium happens to be an open network. The visual system combines modernist editorial discipline with cryptographic publishing cues: strong type, visible structure, deterministic identifiers, and a small amount of high-signal color.

## Principles

1. **Reading comes first.** Headlines and long-form text use a warm editorial serif and generous line height. Public reading surfaces use restrained near-black to preserve the existing Insider identity; the authoring studio uses warm paper. Protocol details live at the edges instead of interrupting the story.
2. **Cryptographic, not cyberpunk cosplay.** Use hashes, ledgers, grids, routes, and machine-readable labels when they communicate something real. Avoid fake terminals, neon overload, green rain, padlocks, and fabricated network activity.
3. **Expose the publishing system.** A story can show its source format, canonical home, access level, record ID, and syndication route. These details make the open publishing model tangible.
4. **Use contrast as hierarchy.** Near-black is the public reading layer, warm paper is the working studio, and orange marks actions or important signals. Acid green is reserved for tiny status-like accents.
5. **Prefer durable forms.** Square corners, one-pixel rules, offset shadows, modular grids, and asymmetrical registration marks should carry the identity more than decorative illustration.

## Public tokens

| Role | Token | Value |
| --- | --- | --- |
| Reading surface | `--paper` | `#050505` |
| Elevated surface | `--paper-bright` | `#10100f` |
| Primary ink | `--ink` | `#f4f0e7` |
| Secondary ink | `--ink-soft` | `#d1cdc4` |
| Rules and grids | `--rule` | `#353430` |
| Primary signal | `--amber` | `#ff6719` |
| Text-safe orange | `--amber-deep` | `#ff8c50` |
| Live/status accent | `--signal` | `#dfff73` |

The editorial studio deliberately inverts to warm paper (`#f3f0e7`) and dark ink (`#11110e`) so long authoring sessions and form state remain calm and legible. Headlines and titles use the self-hosted Montserrat variable font at weights 700–800. Article copy, deks, summaries, and other sustained reading currently use Times New Roman, with Times, Georgia, and the browser serif as system fallbacks, to create a tighter newspaper texture. Interface text uses Helvetica Neue or Helvetica. Identifiers, routes, labels, and compact metadata use the system monospace stack. Montserrat is served locally as WOFF2 with its SIL Open Font License retained beside the assets; the public page makes no runtime request to a font provider. The previously bundled Newsreader files remain available while the reading-face trial is evaluated, but public pages no longer request them.

## Components

- **No eyebrow labels.** Page and section headings stand on their own, without decorative labels above them. Keep useful status information in ordinary text or functional controls.
- **Publication calendar** grids fit the remaining browser height on desktop. Month cells show compact destination-labeled entries and an accurate link to the rest; busy Week columns scroll independently. Keep the complete schedule and editing controls accessible through the entries and Agenda view. Phones use the compact date grid with the agenda below.

- **Studio pages** share the publication calendar's layout through `studio-panel` and `studio-page-heading`: the same page gutters, 800-weight Montserrat title, Helvetica description, and vertical spacing. Keep these rules in `studio.css`; new editorial pages should not define separate page-title sizes or outer padding. Lists, settings, and cards use the same interface type scale, while article and email previews retain their publication formatting.
- The **headline ticker** is a slim black register above the main navigation, shared visually with `btcpp.dev`. On the front page it carries real recent headlines and their access labels; on inner pages a static protocol register names the edition and open distribution formats. It must never pretend to display live status.
- The supplied white **bitcoin++ Insider Edition** lockup is the authoritative publication mark. Preserve its proportions and framed construction; place it on black and do not reconstruct it from live text. The compact `++` cipher remains available as a secondary graphic device, not as a replacement logo.
- Email mastheads use `emailBrandHeader` with an absolute URL to `insider-email-logo.png`, a tightly framed crop of the supplied white artwork. Use the PNG for email-client compatibility, preserve its black background and aspect ratio, and use neutral receipt borders rather than green branding.
- **Registers and ledgers** use compact uppercase monospace type, thin rules, and real publication metadata. The eight-character entry code is a deterministic SHA-256-derived display identifier for a slug, not a security claim or canonical content hash.
- The **network field** is the main dark interruption on a public page. It explains concrete routes such as the canonical web archive, email, NIP-23, and RSS.
- **Signal panels** use orange for subscription and membership actions. Keep orange away from long passages; pale orange is the accessible small-text color on black.
- **Story artwork** may use documentary photography, diagrams, schematics, halftones, duotones, or restrained generated abstractions. Favor one dominant shape and visible negative space. Do not place essential metadata inside an image.
- The **front page** follows a recognizable newspaper hierarchy: dated edition line, lead report, current video desk, subscription prompt, then a dense newsline archive. Brand atmosphere must not push the journalism below the first viewport.
- The **newsline archive** is a ruled list rather than a card grid. Every row exposes format/series, date, headline, dek, access state, and a clear read/watch/listen action; compact art helps scanning without turning the archive into a gallery.
- **Podcasts** in the main navigation opens the episode archive at `/podcasts`, with published episodes in newest-first order and links to their listening pages and show notes. Keep the subscription feed explicitly labeled “Subscribe via RSS” or “Podcast RSS”; a reader-facing navigation label should not open raw XML without saying so.
- The **video desk** autoplays only public Video publications, muted and inline, with visible controls. Reduced-motion and data-saving preferences disable autoplay. Protected video and its media URL never enter this surface.
- **Transactional receipts** use the official white Insider Edition lockup on a compact black masthead above a warm-paper, print-friendly ledger. Montserrat carries the receipt title and totals; the interface and monospace faces carry line items and references. Branding never hides the legal merchant, currency, tax, service period, refund state, or payment reference, and receipt email contains no marketing open pixel.
- An **article masthead** is left-anchored rather than centered: register, headline, dek, byline, and access explanation share the publication's left edge with restrained vertical spacing. On wide screens the reading column stays on that edge and the source ledger becomes a secondary right rail; on narrow screens the ledger returns above the article body.
- Articles published openly from the start omit the access-policy box. Retain it for subscriber/member access, scheduled public releases, and reader-funded openings, including their funding attribution.
- Once an article opens to the public, its access box thanks the readers who made that possible. Non-members see “Don't be a freeloader” and a “Pay Your Share Too” link to membership options; existing members and readers of a closed publication do not see the upsell.
- **Share this article** opens the gift-read purchase page for member articles. Offer preset and custom quantities, optional buyer access, one reusable share link, and remaining/claimed counts. Recipients explicitly claim access after signing in; link previews never consume reads. See [gift reads](gift-reads.md).

## Editorial images

Cover images should remain intelligible after mild desaturation and contrast treatment. Prefer 3:2 or 16:9 source images at least 1600 pixels wide. Alt text describes the image itself; the surrounding headline already supplies story context. When there is no cover, the system generates a grid/orbit composition around the story’s deterministic entry code.

## Interaction and accessibility

- Every keyboard focus state uses a visible amber outline.
- Body text and functional labels must meet WCAG AA contrast. Use `--amber-deep`, not saturated orange, for small text on black. Apply the inverse text-safe token inside the light studio.
- Motion is limited to short hover transitions, the headline ticker, and the muted front-page video. The ticker stops and video autoplay is disabled when `prefers-reduced-motion` is set; data-saving mode also disables video autoplay.
- On small screens, protocol metadata collapses before editorial content does. The wordmark remains horizontal, reading ledgers become two columns, and network routes become a vertical list.

## Voice

Always write **bitcoin++** with a lowercase **b**, including at the start of a
sentence, in headings, metadata, emails, feeds, and image captions. Uppercase
register styles must preserve the lowercase brand name; use the `brand-name`
class when the surrounding label is uppercase.

Labels are terse and factual: `ENTRY`, `FORMAT`, `ACCESS`, `CANONICAL`, `SYNDICATION`. Headlines stay human and editorial. Never fabricate verification, liveness, block height, relay count, readership, or other telemetry just to make a page look technical.
