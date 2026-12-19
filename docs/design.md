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

The editorial studio deliberately inverts to warm paper (`#f3f0e7`) and dark ink (`#11110e`) so long authoring sessions and form state remain calm and legible. Headlines and titles use the self-hosted Montserrat variable font at weights 700–800. Article copy, deks, summaries, and other sustained reading currently use Times New Roman, with Times, Georgia, and the browser serif as system fallbacks, to create a tighter newspaper texture. Interface text uses Helvetica Neue or Helvetica. Interface labels and metadata use natural casing, ordinary letter spacing, and the interface sans-serif. Reserve monospace for code and identifiers. Montserrat is served locally as WOFF2 with its SIL Open Font License retained beside the assets; the public page makes no runtime request to a font provider. The previously bundled Newsreader files remain available while the reading-face trial is evaluated, but public pages no longer request them.

## Components

- **No eyebrow labels or forced all caps.** Page and section headings stand on their own, without decorative labels above them. Place useful story metadata below the headline in ordinary text. Use natural casing and normal letter spacing for navigation, status labels, buttons, dates, checkout, and studio controls. Preserve proper names, real acronyms, and the supplied logo artwork.
- **Publication calendar** grids fit the remaining browser height on desktop. Month cells show compact destination-labeled entries and an accurate link to the rest; busy Week columns scroll independently. Keep the complete schedule and editing controls accessible through the entries and Agenda view. Phones use the compact date grid with the agenda below.

- **Studio pages** share the publication calendar's layout through `studio-panel` and `studio-page-heading`: the same page gutters, 800-weight Montserrat title, Helvetica description, and vertical spacing. Keep these rules in `studio.css`; new editorial pages should not define separate page-title sizes or outer padding. Lists, settings, and cards use the same interface type scale, while article and email previews retain their publication formatting.
- **Article review** opens on the full-width document when suggestions are pending. Embed each comparison at its original passage, with the contributor, note, Accept, Decline, Edit suggestion, and Reply controls attached to the block. **Inline** shows removed and added lines consecutively; **Side by side** aligns current and proposed lines in two columns. Both retain line numbers and highlight the exact changed words, using red strike-throughs and purple underlines. Keep general discussion behind the optional Comments button. The comparison shows literal Markdown, including formatting changes; **Edit Markdown** returns to the native editor. Selecting unchanged text exposes Comment and Suggest change. Contributors revise their own proposals with an explicit Update suggestion action. Accepting applies the complete suggestion; label actions with the total change count when it spans multiple changes. Display overlapping proposals separately, and label stale comparisons as earlier writing rather than guessing their location. Preserve unfinished writing, replies, and the chosen layout when refreshing the review. Keep history under More; contributors see the workspace without Studio navigation. Markdown remains the source format, and saving is explicit.
- **Editor controls** occupy one toolbar directly above the document: Edit Markdown, Inline, and Side by side select the view; Comments toggles the optional sidebar. Show the save action while writing and keep settings beside it. Put writing mode, unsaved changes, version history, navigation, and draft deletion in the More popover, which must not move the document. Place draft status beside the page title. On phones, wrap the toolbar into compact rows and shorten the visible settings label.
- **Delete draft** is visible in the publication list and editor for the draft's authors and editors. A confirmation names the draft and explains that its notes, suggestions, history, and board card are permanently removed. Scheduled or previously published posts cannot be deleted here; payment, access, and delivery records are preserved. Private copies already staged on X require separate removal in X.
- The **headline ticker** is a slim black row above the main navigation, with a compact official logo, real recent headlines, and naturally cased access labels. It must never pretend to display live status.
- The supplied white **bitcoin++ Insider Edition** lockup is the authoritative publication mark. Preserve its proportions and framed construction; place it on black and do not reconstruct it from live text. The compact `++` cipher remains available as a secondary graphic device, not as a replacement logo.
- Email mastheads use `emailBrandHeader` with an absolute URL to `insider-email-logo.png`, a tightly framed crop of the supplied white artwork. Use the PNG for email-client compatibility, preserve its black background and aspect ratio, and use neutral receipt borders rather than green branding.
- **Metadata** should be useful and understated. Avoid decorative entry labels or protocol codes around a headline. The eight-character code used in fallback artwork is a deterministic SHA-256-derived display identifier for a slug, not a security claim or canonical content hash.
- The **network field** is the main dark interruption on a public page. It explains concrete routes such as the canonical web archive, email, NIP-23, and RSS.
- **Signal panels** use orange for subscription and membership actions. Keep orange away from long passages; pale orange is the accessible small-text color on black.
- **Story artwork** may use documentary photography, diagrams, schematics, halftones, duotones, or restrained generated abstractions. Favor one dominant shape and visible negative space. Do not place essential metadata inside an image.
- The **front page** follows a recognizable newspaper hierarchy: dated edition line, lead report, current video desk, subscription prompt, then a dense newsline archive. Brand atmosphere must not push the journalism below the first viewport.
- The **newsline archive** is a ruled list rather than a card grid. Every row exposes format/series, date, headline, dek, access state, and a clear read/watch/listen action; compact art helps scanning without turning the archive into a gallery.
- **Explore** in the main navigation opens `/search`, combining keyword search and section browsing. Section buttons show matching counts and preserve the query; search and pagination preserve the chosen section. Podcasts is a section alongside the other editorial series. Old `/sections` URLs redirect here. The footer retains the dedicated listening archive at `/podcasts`, with the subscription feed explicitly labeled “Podcast RSS”.
- The **publication footer** groups discovery, participation, and feed links. Authors belongs here; bylines remain direct links to author archives. Write for us, Support us, and Advertise with us open dedicated pages with a concrete next action.
- **Reader support** shows confirmed total sats at the top of the article's right sidebar and on story cards, including home, search, author archives, and recommendations. The sidebar tip button opens an amount picker followed by the existing QR checkout. Totals come from the payment ledger, include historical tips, and exclude unpaid or refunded invoices. An unavailable total must never appear as zero. Reserve bright green highlights for open-access and payment information; source details and other sidebar links use neutral colors.
- The **video desk** autoplays only public Video publications, muted and inline, with visible controls. Reduced-motion and data-saving preferences disable autoplay. Protected video and its media URL never enter this surface.
- **Transactional receipts** use the official white Insider Edition lockup on a compact black masthead above a warm-paper, print-friendly ledger. Montserrat carries the receipt title and totals; the interface and monospace faces carry line items and references. Branding never hides the legal merchant, currency, tax, service period, refund state, or payment reference, and receipt email contains no marketing open pixel.
- An **article masthead** is left-anchored rather than centered: headline, dek, and byline share the publication's left edge with restrained vertical spacing. Omit the kind, section, reading time, and access metadata row from the masthead. Any necessary access explanation appears separately below it. On wide screens the reading column stays on that edge. The right sidebar starts with tips, followed by authors, related links, and the Markdown source link and digest. Sharing comes last, directly below the Markdown box, including when the sidebar stacks below the article on narrow screens. Article tags appear below the body in the main reading column, before the tip widget.
- Members-only articles use an orange rule to the left of the title, with an accessible description, instead of a membership notice. Apply the rule to the article's current access level, so it disappears when the article becomes public. Articles published openly from the start also omit the access-policy box. Retain that box for free-subscriber access and reader-funded or scheduled public openings, including their funding attribution.
- Active public-release goals share the **Keep reading** paywall at the end of the preview. Show funding progress, article unlock, and membership options in that single box. Put the article unlock button first, with the returning-reader sign-in button directly below it. Show the extra Lightning contribution controls only to signed-in readers on a paywalled preview; signed-out readers keep the funding progress, article unlock, sign-in, and membership options. Readers who already have access see the full article without a funding or purchase prompt. Article purchases through the regular checkout count toward the active goal after settlement and use the campaign's article price.
- Once a public-release goal is reached, keep the top “Readers opened this article for everyone” box compact with the completed progress bar, funded and target amounts, and contributor credits. Put the amount picker and “Pay your part” action in a separate green-outlined support box below the article body and tags, using the shared Lightning contribution flow. Omit the duplicate access-policy notice. Existing members do not see these support boxes, and a closed publication does not offer contributions.
- Publicly credited contributors show their current bitcoin++ avatar and profile link alongside their saved credit name, both while funding and after release. Use the author profile cache and initials fallback, including when an image fails to load. Do not look up or display private payer identities or restore deleted profiles. Avatars are presentation data, not additions to historical payment records.
- The sharing widget sits at the very bottom of the article's right sidebar, below the Markdown box. Public articles show **Share this story** with share and email actions. Member articles show **Share this article** and **Buy gift reads**, including when the viewer already has reading access. A buyer sees their remaining gift reads, **Copy gift link**, and **Buy more reads**; exhausted or refunded inventory offers a top-up. Counts and signed links are private to the buyer. An article opened to everyone returns to ordinary sharing. The purchase page offers preset and custom quantities, optional buyer access, and one reusable gift link. Recipients explicitly claim access after signing in; viewing or copying a link never consumes reads. See [gift reads](gift-reads.md).

## Editorial images

Cover images should remain intelligible after mild desaturation and contrast treatment. Prefer 3:2 or 16:9 source images at least 1600 pixels wide. Alt text describes the image itself; the surrounding headline already supplies story context. When there is no cover, the system generates a grid/orbit composition around the story’s deterministic entry code.

## Interaction and accessibility

- Article reading progress stays in the right rail on desktop and in a slim bottom bar at widths up to 850px. Measure only the rendered article body, excluding covers, funding controls, recommendations, and the footer. Label paywalled content “Preview read.” Recalculate after resizing or media loads; hide the mobile bar outside the reading area. Use neutral colors and native accessible progress semantics. Reading position is neither stored nor sent to analytics.
- Every keyboard focus state uses a visible amber outline.
- Body text and functional labels must meet WCAG AA contrast. Use `--amber-deep`, not saturated orange, for small text on black. Apply the inverse text-safe token inside the light studio.
- Motion is limited to short hover transitions, the headline ticker, and the muted front-page video. The ticker stops and video autoplay is disabled when `prefers-reduced-motion` is set; data-saving mode also disables video autoplay.
- On small screens, protocol metadata collapses before editorial content does. The wordmark remains horizontal, reading ledgers become two columns, and network routes become a vertical list.

## Voice

Always write **bitcoin++** with a lowercase **b**, including at the start of a
sentence, in headings, metadata, emails, feeds, and image captions. Preserve the official casing of proper names and acronyms; do not apply uppercase or lowercase transforms to surrounding text.

Every visible text rendering of **bitcoin++** uses **Ubuntu Bold Italic (700)**.
Keep the natural spacing of “bitcoin”; overlap only the second plus by `-.16em`
so the plus signs touch, matching the shared btcpp.dev wordmark. The local
`brand-wordmark.css` and `brand-wordmark.js` apply this consistently to page copy,
article text, and dynamically added interface messages. Preserve the original
text in code, editable fields, URLs, and accessible labels. The supplied Insider
logo artwork remains the masthead mark. Bundle the Ubuntu font and its license
locally rather than depending on a third-party font service.

Labels are brief, factual, and naturally cased: “Open access”, “Read story”, “Copy invoice”. Headlines stay human and editorial. Never fabricate verification, liveness, block height, relay count, readership, or other telemetry just to make a page look technical.
