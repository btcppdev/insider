// Reading position is local to this page; it sends and stores no reader data.
(() => {
  const body = document.querySelector('[data-reading-body]');
  const tracker = document.querySelector('[data-reading-progress]');
  if (!body || !tracker || (!body.children.length && !body.textContent.trim())) return;
  const bar = tracker.querySelector('progress');
  const label = tracker.querySelector('[data-reading-percent]');
  const mobile = window.matchMedia('(max-width:850px)');
  let frame = 0, previous = -1;
  tracker.hidden = false;

  function update() {
    frame = 0;
    // A payment dialog fixes the page in place; retain its reading position.
    if (document.documentElement.classList.contains('tip-dialog-open')) return;
    const rect = body.getBoundingClientRect();
    const viewport = window.visualViewport;
    const top = (viewport?.offsetTop || 0) + (mobile.matches ? 20 : 28);
    const bottom = (viewport?.offsetTop || 0) + (viewport?.height || window.innerHeight)
      - (mobile.matches ? tracker.getBoundingClientRect().height + 20 : 28);
    const remainingScroll = rect.height - (bottom - top);
    // Short articles finish when their last line is visible. Longer articles
    // start at the first paragraph and finish at the last, excluding the footer.
    const fraction = remainingScroll <= 0 ? (rect.bottom <= bottom ? 1 : 0) : (top - rect.top) / remainingScroll;
    const percent = Math.max(0, Math.min(100, Math.round(fraction * 100)));
    if (percent !== previous) {
      bar.value = percent;
      bar.textContent = label.textContent = `${percent}%`;
      previous = percent;
    }
    tracker.dataset.readingActive = String(rect.height > 0 && rect.top < bottom && rect.bottom > top);
  }
  function schedule() {
    if (!frame) frame = requestAnimationFrame(update);
  }
  window.addEventListener('scroll', schedule, {passive:true});
  window.addEventListener('resize', schedule, {passive:true});
  window.addEventListener('pageshow', schedule);
  window.visualViewport?.addEventListener('resize', schedule, {passive:true});
  document.addEventListener('load', schedule, true);
  document.fonts?.ready.then(schedule);
  if (typeof ResizeObserver !== 'undefined') {
    const observer = new ResizeObserver(schedule);
    observer.observe(body);
    observer.observe(document.body);
  }
  schedule();
})();

// The native details menu also works before JavaScript loads.
document.querySelectorAll('[data-gift-checkout]').forEach(form => {
  const quantity = form.elements.quantity;
  const custom = form.elements.custom_quantity;
  const buyer = form.elements.include_buyer;
  const selectionKey = `insider-gift-selection:${new URL(form.action).pathname}`;
  // Preserve the reader's selection through sign-in and the provider's Back
  // button. Restoring a selection never starts a payment automatically.
  try {
    const saved = JSON.parse(sessionStorage.getItem(selectionKey) || 'null');
    if (saved && ['5','10','25','custom'].includes(saved.quantity)) {
      const count = Number(saved.custom);
      const validCustom = Number.isInteger(count) && count >= 1 && count <= 1000;
      if (saved.quantity !== 'custom' || validCustom) {
        quantity.value = saved.quantity;
        if (validCustom) custom.value = String(count);
        if (buyer && typeof saved.includeBuyer === 'boolean') buyer.checked = saved.includeBuyer;
      }
    }
  } catch (_) {}
  const update = () => {
    const isCustom = quantity.value === 'custom';
    custom.required = isCustom;
    if (!isCustom) custom.value = '';
    const count = Number(isCustom ? custom.value : quantity.value);
    const valid = Number.isInteger(count) && count >= 1 && count <= 1000;
    form.querySelector('[data-gift-total]').textContent = valid
      ? new Intl.NumberFormat('en-US', {style: 'currency', currency: 'USD'}).format((count + (buyer?.checked ? 1 : 0)) * 2.10)
      : 'Choose 1–1,000 reads';
    try { sessionStorage.setItem(selectionKey, JSON.stringify({quantity:quantity.value, custom:custom.value, includeBuyer:buyer?.checked || false})); } catch (_) {}
  };
  const selectCustom = () => { quantity.value = 'custom'; update(); };
  custom.addEventListener('focus', selectCustom);
  custom.addEventListener('input', selectCustom);
  form.querySelector('[data-gift-custom]').addEventListener('click', () => custom.focus());
  form.querySelector('#gift-custom-option').addEventListener('change', () => {
    if (quantity.value === 'custom') custom.focus();
  });
  form.addEventListener('input', update);
  form.addEventListener('change', update);
  const requestID = form.elements.request_id;
  const quoteExpiry = form.elements.quote_expires_at;
  const initialID = requestID.value, initialExpiry = quoteExpiry.value;
  form.addEventListener('submit', event => {
    const provider = event.submitter?.value;
    if (provider !== 'stripe' && provider !== 'opennode') return;
    const count = Number(quantity.value === 'custom' ? custom.value : quantity.value);
    const choice = `${provider}:${count}:${buyer?.checked ? 1 : 0}`;
    const key = `insider-gift-checkout:${form.dataset.person}:${new URL(form.action).pathname}:${choice}`;
    // Retry the same immutable quote; changing quantity or provider is a new
    // choice, including when the reader returns from hosted checkout via Back.
    try {
      const saved = JSON.parse(sessionStorage.getItem(key) || 'null');
      if (saved?.id && Date.parse(saved.expires) > Date.now()) {
        requestID.value = saved.id; quoteExpiry.value = saved.expires;
      } else {
        requestID.value = crypto.randomUUID(); quoteExpiry.value = initialExpiry;
        sessionStorage.setItem(key, JSON.stringify({id:requestID.value, expires:quoteExpiry.value}));
      }
    } catch (_) {
      requestID.value = `${initialID}-${provider}-${count}-${buyer?.checked ? 1 : 0}`;
      quoteExpiry.value = initialExpiry;
    }
  });
  update();
});
document.querySelectorAll('[data-member-gift-create]').forEach(form => {
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const button = form.querySelector('button');
    const input = form.querySelector('input[readonly]');
    const status = form.querySelector('[data-gift-copy-status]');
    if (button.disabled) return;
    button.disabled = true;
    status.hidden = false;
    try {
      if (!input.value) {
        status.textContent = 'Preparing your gift link…';
        const response = await fetch(form.action, {method:'POST', body:new URLSearchParams(new FormData(form)), headers:{Accept:'application/json'}});
        if (!response.ok) throw new Error(response.status === 401 ? 'Sign in again to share this article.' : response.status === 409 ? 'No included reads are available. Check your allowance in your account.' : 'Could not create the link. Refresh the page and try again.');
        const result = await response.json();
        input.value = result.url;
      }
      try {
        await navigator.clipboard.writeText(input.value);
        status.textContent = 'Link copied. Ready to share.';
      } catch {
        input.hidden = false;
        input.focus(); input.select();
        status.textContent = 'Link selected. Copy it to share.';
      }
    } catch (error) {
      status.textContent = error.message;
    } finally {
      button.disabled = false;
    }
  });
});
document.querySelectorAll('[data-gift-copy]').forEach(button => {
  button.addEventListener('click', async () => {
    const panel = button.closest('.gift-link-panel, .article-gift-share');
    const input = panel.querySelector('input[readonly]');
    const status = panel.querySelector('[data-gift-copy-status]');
    status.hidden = false;
    try {
      await navigator.clipboard.writeText(input.value);
      status.textContent = 'Link copied. Ready to share.';
    } catch {
      input.hidden = false;
      input.focus(); input.select();
      status.textContent = 'Link selected. Copy it to share.';
    }
  });
});

document.querySelectorAll('.mobile-menu, .studio-menu').forEach(menu => {
  const trigger = menu.querySelector('summary');
  document.addEventListener('click', event => {
    if (menu.open && !menu.contains(event.target)) menu.open = false;
  });
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && menu.open) {
      menu.open = false;
      trigger.focus();
    }
  });
  menu.addEventListener('focusout', event => {
    if (event.relatedTarget && !menu.contains(event.relatedTarget)) menu.open = false;
  });
});

document.addEventListener("click", async (event) => {
  const button = event.target.closest("[data-share]");
  if (!button) return;
  const data = { title: button.dataset.title, url: button.dataset.url };
  try {
    if (navigator.share) await navigator.share(data);
    else {
      await navigator.clipboard.writeText(data.url);
      const previous = button.textContent;
      button.textContent = "Copied";
      window.setTimeout(() => { button.textContent = previous; }, 1600);
    }
  } catch (error) {
    if (error.name !== "AbortError") window.location.href = `mailto:?subject=${encodeURIComponent(data.title)}&body=${encodeURIComponent(data.url)}`;
  }
});

// Bulk selection only changes the publication checkboxes. Saving remains explicit.
document.querySelectorAll('[data-stream-selection]').forEach(toolbar => {
  const fieldset = toolbar.closest('fieldset');
  const streams = Array.from(fieldset.querySelectorAll('input[type="checkbox"][name="streams"]'));
  const selectAll = toolbar.querySelector('[data-select-streams="all"]');
  const clearSelection = toolbar.querySelector('[data-select-streams="none"]');
  const count = toolbar.querySelector('[data-stream-selection-count]');
  function updateSelection() {
    const selected = streams.filter(stream => stream.checked).length;
    count.textContent = `${selected} of ${streams.length} selected`;
    selectAll.disabled = selected === streams.length;
    clearSelection.disabled = selected === 0;
    streams.forEach(stream => {
      stream.closest('label').querySelector('[data-stream-selection-label]').textContent = stream.checked ? 'Selected' : 'Not selected';
    });
  }
  toolbar.addEventListener('click', event => {
    const button = event.target.closest('[data-select-streams]');
    if (!button) return;
    streams.forEach(stream => { stream.checked = button.dataset.selectStreams === 'all'; });
    updateSelection();
  });
  streams.forEach(stream => stream.addEventListener('change', updateSelection));
  updateSelection();
  toolbar.hidden = false;
});

// Settings stay in the same document and form, so opening/closing never saves,
// navigates away from, or resets the draft. Without JS the section stays inline.
(() => {
  const section = document.getElementById('publication-options');
  const form = document.getElementById('publication-editor');
  const trigger = document.querySelector('[data-open-settings]');
  if (!section || !form || !trigger || typeof HTMLDialogElement === 'undefined') return;
  const dialog = document.createElement('dialog');
  dialog.id = section.id;
  dialog.className = section.className;
  dialog.setAttribute('aria-labelledby', section.getAttribute('aria-labelledby'));
  dialog.append(...section.childNodes);
  section.replaceWith(dialog);
  const heading = dialog.querySelector('#publication-options-title');
  trigger.setAttribute('aria-haspopup', 'dialog');
  trigger.setAttribute('aria-controls', dialog.id);
  trigger.setAttribute('aria-expanded', 'false');
  function openSettings(focusHeading = true) {
    if (!dialog.open) dialog.showModal();
    document.body.classList.add('editor-settings-open');
    trigger.setAttribute('aria-expanded', 'true');
    if (focusHeading) heading.focus();
  }
  trigger.addEventListener('click', event => {
    event.preventDefault();
    openSettings();
  });
  dialog.querySelectorAll('[data-close-settings]').forEach(button => {
    button.hidden = false;
    button.addEventListener('click', () => dialog.close());
  });
  dialog.addEventListener('close', () => {
    document.body.classList.remove('editor-settings-open');
    trigger.setAttribute('aria-expanded', 'false');
  });
  // Native validation must reveal the relevant view before focusing its field.
  // Capture on document: settings controls belong to the form via form="…".
  let revealingInvalidField = false;
  document.addEventListener('invalid', event => {
    if (event.target.form !== form) return;
    // Native validation focuses the first invalid field after dispatching all
    // invalid events. Later fields must not hide that first field again.
    if (!revealingInvalidField) {
      revealingInvalidField = true;
      setTimeout(() => { revealingInvalidField = false; }, 0);
      if (dialog.contains(event.target)) openSettings(false);
      else if (dialog.open) dialog.close();
    } else {
      // Keep other hidden invalid controls from requesting focus. The browser
      // still blocks submission and will report them after the first is fixed.
      event.preventDefault();
    }
    for (let parent = event.target.parentElement; parent; parent = parent.parentElement) {
      if (parent.tagName === 'DETAILS') parent.open = true;
    }
  }, true);
})();

document.querySelectorAll('[data-auto-grow]').forEach(input => {
  function resize() {
    input.style.height = 'auto';
    input.style.height = `${input.scrollHeight}px`;
  }
  input.addEventListener('input', resize);
  window.addEventListener('resize', resize);
  resize();
  document.fonts?.ready.then(resize);
});

document.querySelectorAll("[data-schedule-time]").forEach((input) => {
  const output = input.parentElement.querySelector("[data-schedule-resolution]");
  if (!output) return;
  const original = output.textContent;
  let requestNumber = 0;
  async function resolveTime() {
    const currentRequest = ++requestNumber;
    if (!input.value) {
      output.textContent = original;
      return;
    }
    output.textContent = "Resolving exact publication time…";
    try {
      const response = await fetch("/studio/schedule/resolve?local=" + encodeURIComponent(input.value), {
        credentials: "same-origin",
        headers: {"Accept": "application/json"}
      });
      const payload = await response.json();
      if (currentRequest !== requestNumber) return;
      if (!response.ok || payload.valid === false || payload.error) throw new Error(payload.error || "Could not resolve this time.");
      output.textContent = payload.local + " (" + payload.offset + ") · " + payload.utc;
    } catch (error) {
      if (currentRequest !== requestNumber) return;
      output.textContent = error?.message || "Could not resolve this time.";
    }
  }
  input.addEventListener("change", resolveTime);
  input.addEventListener("input", resolveTime);
  if (input.value) resolveTime();
});

document.querySelectorAll("[data-x-draft-panel]").forEach((panel) => {
  let polls = 0;
  const timer = window.setInterval(async () => {
    if (++polls > 180) { window.clearInterval(timer); return; }
    try {
      const response = await fetch(panel.dataset.statusUrl, {credentials: "same-origin", headers: {Accept: "application/json"}});
      if (!response.ok) return;
      const {data: status} = await response.json();
      if (!status || typeof status.message !== "string") return;
      panel.querySelector("[data-x-draft-message]").textContent = status.message;
      panel.querySelector("[data-x-draft-link]").hidden = !status.current;
      panel.querySelector("[data-x-draft-cleanup]").hidden = !status.has_obsolete;
      if (status.state === "inactive") window.clearInterval(timer);
    } catch (_) {
      // Status updates never reload the editor or discard unsaved writing.
    }
  }, 5000);
});

document.querySelectorAll("[data-nostr-signing-panel]").forEach((panel) => {
  const activeStates = new Set(["requesting", "awaiting_approval"]);
  if (!activeStates.has(panel.dataset.state)) return;
  let writingChanged = false;
  const markChanged = (event) => {
    if (event.target.form?.id === "publication-editor") writingChanged = true;
  };
  document.addEventListener("input", markChanged);
  document.addEventListener("change", markChanged);
  let polls = 0;
  const timer = window.setInterval(async () => {
    polls += 1;
    if (polls > 450) {
      window.clearInterval(timer);
      return;
    }
    try {
      const response = await fetch(panel.dataset.statusUrl, {
        credentials: "same-origin",
        headers: {"Accept": "application/json"}
      });
      if (!response.ok) return;
      const status = await response.json();
      const current = String(Boolean(status.current));
      const authorizationURL = status.authorization_url || "";
      if (status.state !== panel.dataset.state || current !== panel.dataset.current || authorizationURL !== panel.dataset.authorizationUrl) {
        window.clearInterval(timer);
        // A signature can arrive while someone is writing the next edit.
        // Saving will render fresh status without discarding that work.
        if (!writingChanged) window.location.reload();
      }
    } catch (_) {
      // A transient poll failure does not cancel the server-side signing request.
    }
  }, 2000);
});

const markdownEditor = document.querySelector("[data-markdown-editor]");
const editorStatus = document.querySelector("[data-editor-status]");
const previewBreakButton = document.querySelector("[data-preview-break]");
const xEmbedButton = document.querySelector("[data-x-embed]");
const youtubeEmbedButton = document.querySelector("[data-youtube-embed]");
const publicationKind = document.querySelector('[name="kind"]');

if (previewBreakButton && markdownEditor && editorStatus) {
  previewBreakButton.addEventListener("click", () => {
    const marker = "<!--insider-preview-->";
    editorStatus.className = "asset-status";
    if (markdownEditor.value.includes(marker)) {
      editorStatus.classList.add("asset-status--error");
      editorStatus.textContent = "This story already has a preview end. Delete the existing marker before moving it.";
      markdownEditor.focus();
      return;
    }
    insertMarkdown(markdownEditor, marker);
    editorStatus.classList.add("asset-status--success");
    editorStatus.textContent = "Preview end set. Protected readers will see only the story above this marker.";
    markdownEditor.focus();
  });
}

const accessSelect = document.querySelector('[name="access"]');
const tagsInput = document.querySelector('[name="tags"]');
const publicAtInput = document.querySelector('[name="public_at"]');
const paywallReview = document.querySelector("[data-paywall-review]");
const paywallAcknowledgement = document.querySelector("[data-paywall-acknowledgement]");

if (accessSelect && tagsInput && publicAtInput && paywallReview && paywallAcknowledgement) {
  const publicInterestTags = new Set(["breaking", "security", "security-advisory", "vulnerability", "cve"]);
  function refreshPaywallReview() {
    const tags = tagsInput.value.split(/[,\n]/).map((tag) => tag.trim().toLowerCase()).filter(Boolean);
    const required = accessSelect.value === "members" && !publicAtInput.value && tags.some((tag) => publicInterestTags.has(tag));
    paywallReview.hidden = !required;
    paywallAcknowledgement.required = required;
  }
  accessSelect.addEventListener("change", refreshPaywallReview);
  tagsInput.addEventListener("input", refreshPaywallReview);
  publicAtInput.addEventListener("input", refreshPaywallReview);
  refreshPaywallReview();
}

const embedDialog = document.getElementById("embed-dialog");
if (embedDialog && typeof embedDialog.showModal === "function" && markdownEditor && editorStatus) {
  const form = embedDialog.querySelector("[data-embed-form]");
  const input = embedDialog.querySelector("#embed-url");
  const error = embedDialog.querySelector("#embed-url-error");
  const title = embedDialog.querySelector("#embed-dialog-title");
  const description = embedDialog.querySelector("#embed-dialog-description");
  const label = embedDialog.querySelector("[data-embed-label]");
  const help = embedDialog.querySelector("#embed-url-help");
  const submit = embedDialog.querySelector("[data-insert-embed]");
  let activeEmbed;
  let trigger;
  let selection;
  const embeds = [
    {button: xEmbedButton, title: "Embed an X post", description: "Add a post from X or Twitter to your story.", label: "Post URL", placeholder: "https://x.com/username/status/1234567890", help: "Paste the link to a specific post, rather than a profile.", canonical: canonicalXPostURL, linkText: "View post on X", marker: "x-embed", error: "Enter an X or Twitter post URL with /status/ followed by the post number.", success: "X post added."},
    {button: youtubeEmbedButton, title: "Embed a YouTube video", description: "Add a YouTube video to your story.", label: "Video URL", placeholder: "https://www.youtube.com/watch?v=…", help: "YouTube watch, share, Shorts and live video links work here.", canonical: canonicalYouTubeVideoURL, linkText: "Watch video on YouTube", marker: "youtube-embed", error: "Enter a valid YouTube video link, such as a watch or youtu.be URL.", success: "YouTube video added."}
  ];
  function clearEmbedError() {
    error.hidden = true;
    error.textContent = "";
    input.removeAttribute("aria-invalid");
  }
  embeds.forEach(embed => {
    if (!embed.button) return;
    embed.button.setAttribute("aria-haspopup", "dialog");
    embed.button.setAttribute("aria-controls", embedDialog.id);
    embed.button.addEventListener("click", () => {
      activeEmbed = embed;
      trigger = embed.button;
      selection = {start: markdownEditor.selectionStart, end: markdownEditor.selectionEnd};
      form.reset();
      clearEmbedError();
      title.textContent = embed.title;
      description.textContent = embed.description;
      label.textContent = embed.label;
      input.placeholder = embed.placeholder;
      help.textContent = embed.help;
      submit.textContent = embed === embeds[0] ? "Insert post" : "Insert video";
      embedDialog.returnValue = "";
      embedDialog.showModal();
      document.body.classList.add("embed-dialog-open");
      input.focus();
    });
  });
  input.addEventListener("input", clearEmbedError);
  embedDialog.querySelectorAll("[data-close-embed]").forEach(button => {
    button.addEventListener("click", () => embedDialog.close("cancel"));
  });
  embedDialog.addEventListener("close", () => {
    document.body.classList.remove("embed-dialog-open");
    if (embedDialog.returnValue === "insert") markdownEditor.focus();
    else trigger?.focus({preventScroll: true});
  });
  form.addEventListener("submit", event => {
    event.preventDefault();
    if (!activeEmbed) return;
    const canonical = activeEmbed.canonical(input.value);
    if (!canonical) {
      error.textContent = activeEmbed.error;
      error.hidden = false;
      input.setAttribute("aria-invalid", "true");
      input.focus();
      return;
    }
    // The dialog owns a separate form; inserting never submits or saves the story.
    markdownEditor.setSelectionRange(selection.start, selection.end);
    insertMarkdown(markdownEditor, `[${activeEmbed.linkText}](${canonical} "${activeEmbed.marker}")`);
    editorStatus.className = "asset-status asset-status--success";
    editorStatus.textContent = activeEmbed.success;
    embedDialog.close("insert");
  });
}

document.querySelectorAll("[data-home-stream]").forEach((player) => {
  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  const saveData = Boolean(navigator.connection && navigator.connection.saveData);
  const shouldAutoplay = !reducedMotion && !saveData;
  if (player instanceof HTMLVideoElement) {
    if (!shouldAutoplay) {
      player.autoplay = false;
      player.pause();
      return;
    }
    const playback = player.play();
    if (playback && typeof playback.catch === "function") playback.catch(() => {});
    return;
  }
  if (player instanceof HTMLIFrameElement) {
    player.src = shouldAutoplay ? player.dataset.autoplaySrc : player.dataset.manualSrc;
  }
});

function insertMarkdown(editor, markdown) {
  const start = editor.selectionStart;
  const end = editor.selectionEnd;
  const before = editor.value.slice(0, start);
  const after = editor.value.slice(end);
  const prefix = before && !before.endsWith("\n\n") ? (before.endsWith("\n") ? "\n" : "\n\n") : "";
  const suffix = after && !after.startsWith("\n\n") ? (after.startsWith("\n") ? "\n" : "\n\n") : "";
  editor.setRangeText(prefix + markdown + suffix, start, end, "end");
  editor.dispatchEvent(new Event("input", {bubbles: true}));
}

function canonicalXPostURL(value) {
  let parsed;
  try {
    parsed = new URL(value.trim());
  } catch (_) {
    return "";
  }
  const allowedHosts = new Set(["x.com", "www.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com"]);
  const parts = parsed.pathname.split("/").filter(Boolean);
  if (parsed.protocol !== "https:" || parsed.username || parsed.password || parsed.port || !allowedHosts.has(parsed.hostname.toLowerCase())) return "";
  if (parts.length < 3 || parts[1] !== "status" || !/^[A-Za-z0-9_]{1,15}$/.test(parts[0]) || !/^\d+$/.test(parts[2])) return "";
  return `https://x.com/${parts[0]}/status/${parts[2]}`;
}

function canonicalYouTubeVideoURL(value) {
  let parsed;
  try {
    parsed = new URL(value.trim());
  } catch (_) {
    return "";
  }
  if (parsed.protocol !== "https:" || parsed.username || parsed.password || parsed.port) return "";
  const host = parsed.hostname.toLowerCase();
  const parts = parsed.pathname.split("/").filter(Boolean);
  let videoID = "";
  if (host === "youtu.be" || host === "www.youtu.be") {
    videoID = parts[0] || "";
  } else if (["youtube.com", "www.youtube.com", "m.youtube.com"].includes(host)) {
    if (parts[0] === "watch") videoID = parsed.searchParams.get("v") || "";
    else if (["shorts", "live", "embed"].includes(parts[0])) videoID = parts[1] || "";
  } else if (["youtube-nocookie.com", "www.youtube-nocookie.com"].includes(host) && parts[0] === "embed") {
    videoID = parts[1] || "";
  }
  if (!/^[A-Za-z0-9_-]{11}$/.test(videoID)) return "";
  return `https://www.youtube.com/watch?v=${videoID}`;
}

refreshTipTotals();
document.querySelectorAll("[data-tip-widget]").forEach(setupTipWidget);

async function refreshTipTotals() {
  if (!document.body.hasAttribute("data-tip-totals-enabled")) return;
  const summaries = Array.from(document.querySelectorAll("[data-tip-summary]"));
  const slugs = [...new Set(summaries.map(node => node.dataset.tipSlug))];
  for (let offset = 0; offset < slugs.length; offset += 50) {
    const query = new URLSearchParams();
    slugs.slice(offset, offset + 50).forEach(slug => query.append("slug", slug));
    try {
      const response = await fetch(`/api/tip-totals?${query}`, {headers:{Accept:"application/json"},credentials:"omit",cache:"no-store"});
      if (!response.ok) continue;
      const {totals} = await response.json();
      summaries.forEach(node => {
        const total = totals?.[node.dataset.tipSlug];
        if (!total || !Number.isSafeInteger(total.amount_sats) || total.amount_sats < 0 || !Number.isSafeInteger(total.tip_count) || total.tip_count < 0) return;
        node.textContent = `⚡ ${total.amount_sats.toLocaleString()} sats tipped`;
        node.title = `${total.tip_count.toLocaleString()} confirmed ${total.tip_count === 1 ? "tip" : "tips"}`;
        node.hidden = false;
      });
    } catch (_) { /* Keep totals unavailable rather than inventing a zero. */ }
  }
}

function setupTipWidget(widget) {
  const amountButtons = Array.from(widget.querySelectorAll("[data-tip-amount]"));
  const customAmount = widget.querySelector("[data-tip-custom]");
  const payButton = widget.querySelector("[data-tip-pay]");
  const dialog = widget.querySelector("[data-tip-dialog]");
  const panel = widget.querySelector("[data-tip-invoice]");
  const qr = widget.querySelector("[data-tip-qr]");
  const walletLink = widget.querySelector("[data-tip-wallet]");
  const walletButton = widget.querySelector("[data-tip-webln]");
  const copyButton = widget.querySelector("[data-tip-copy]");
  const invoiceText = widget.querySelector("[data-tip-request]");
  const status = widget.querySelector("[data-tip-status]");
  const retry = widget.querySelector("[data-tip-retry]");
  const expiry = widget.querySelector("[data-tip-expiry]");
  const total = widget.querySelector("[data-tip-total]");
  const picker = widget.querySelector("[data-tip-picker]");
  const readLink = widget.querySelector("[data-tip-read]");
  const contribution = Boolean(widget.dataset.tipFunding);
  let fundingUnlocked = false;
  let fundingRefreshPending = false;
  const scrollPanel = widget.querySelector("[data-tip-scroll]");
  let pageScroll = null;
  function unlockPageScroll() {
    if (!pageScroll) return;
    const root = document.documentElement;
    root.classList.remove("tip-dialog-open");
    ["--tip-page-top", "--tip-page-left", "--tip-page-padding"].forEach(name => root.style.removeProperty(name));
    window.scrollTo({left:pageScroll.x,top:pageScroll.y,behavior:"instant"});
    pageScroll = null;
  }
  function openTipDialog() {
    if (dialog.open) return;
    const root = document.documentElement;
    pageScroll = {x:window.scrollX,y:window.scrollY};
    const scrollbar = window.innerWidth - root.clientWidth;
    const padding = parseFloat(getComputedStyle(document.body).paddingRight) || 0;
    root.style.setProperty("--tip-page-top", `${-pageScroll.y}px`);
    root.style.setProperty("--tip-page-left", `${-pageScroll.x}px`);
    root.style.setProperty("--tip-page-padding", `${padding + scrollbar}px`);
    // A native modal makes the page inert, but does not stop mobile page
    // scrolling. Fix the body in place until close, then restore its position.
    root.classList.add("tip-dialog-open");
    try {
      dialog.showModal();
      if (scrollPanel) scrollPanel.scrollTop = 0;
    } catch (error) {
      unlockPageScroll();
      throw error;
    }
  }
  const storageKey = `insider-tip:${widget.dataset.tipEndpoint}`;
  let selectedAmount = 1000, attempt = null, invoice = null, busy = false, polling = false, pollTimer, clockTimer;
  try {
    const saved = JSON.parse(sessionStorage.getItem(storageKey));
    if (saved && typeof saved.key === "string" && saved.key.length <= 200 && Number.isSafeInteger(saved.amount) && saved.amount >= 21 && saved.amount <= 1000000) attempt = saved;
  } catch (_) {}
  if (attempt) {
    selectedAmount = attempt.amount;
    amountButtons.forEach(button => button.setAttribute("aria-pressed", String(Number(button.dataset.tipAmount) === selectedAmount)));
    if (![1000,5000,21000].includes(selectedAmount)) customAmount.value = selectedAmount;
  }
  const saveAttempt = () => { try { sessionStorage.setItem(storageKey, JSON.stringify(attempt)); } catch (_) {} };
  const terminal = () => invoice && ["paid", "expired", "failed"].includes(invoice.status);
  const validInvoice = () => invoice?.status === "unpaid" && invoice.payment_request && Date.parse(invoice.expires_at) > Date.now();
  const stopTimers = () => { clearTimeout(pollTimer); clearInterval(clockTimer); };
  const fundingPending = () => invoice?.status === "paid" && invoice.funding_status === "pending";
  async function refreshFunding() {
    if (!contribution || fundingRefreshPending) return;
    fundingRefreshPending = true;
    try {
      const response = await fetch(widget.dataset.tipFunding, {headers:{Accept:"application/json"},credentials:"omit",cache:"no-store"});
      if (!response.ok) return;
      const campaign = await response.json();
      if (!["funding","unlocked"].includes(campaign.state) || !Number.isSafeInteger(campaign.funded_cents) || campaign.funded_cents < 0 || !Number.isSafeInteger(campaign.target_cents) || campaign.target_cents <= 0) return;
      const percentage = Math.min(100, Math.floor(campaign.funded_cents * 100 / campaign.target_cents));
      const money = cents => new Intl.NumberFormat("en-US", {style:"currency",currency:"USD",minimumFractionDigits:cents%100?2:0}).format(cents/100);
      document.querySelectorAll("[data-funding-display]").forEach(display => {
        if (display.dataset.fundingEndpoint !== widget.dataset.tipFunding) return;
        display.querySelector("[data-funding-total]").textContent = `${money(campaign.funded_cents)} of ${money(campaign.target_cents)} funded`;
        display.querySelector("[data-funding-percent]").textContent = `${percentage}%`;
        const progress = display.querySelector("progress");
        progress.max = campaign.target_cents; progress.value = campaign.funded_cents; progress.textContent = `${percentage}%`;
      });
      fundingUnlocked = widget.hasAttribute("data-tip-preview") && campaign.state === "unlocked";
      if (readLink) readLink.hidden = !fundingUnlocked;
      if (fundingUnlocked && !dialog.open) window.location.reload();
    } catch (_) { /* The durable payment callback keeps working if this view cannot refresh. */ }
    finally { fundingRefreshPending = false; }
  }
  function schedule() {
    clearTimeout(pollTimer);
    if (dialog.open && attempt?.id && (!terminal() || fundingPending())) pollTimer = setTimeout(poll, 3000);
  }
  function updateClock() {
    if (!invoice) return;
    const remaining = Math.max(0, Math.ceil((Date.parse(invoice.expires_at) - Date.now()) / 1000));
    expiry.textContent = Number.isFinite(remaining) ? `Invoice expires in ${Math.floor(remaining / 60)}:${String(remaining % 60).padStart(2, "0")}` : "";
    if (invoice.status === "unpaid" && !validInvoice()) {
      panel.hidden = true;
      qr.removeAttribute("src");
      walletLink.removeAttribute("href");
      setTipStatus(status, "This invoice has expired.");
      retry.textContent = "Create new invoice";
      retry.hidden = false;
    }
  }
  function render() {
    total.textContent = `${Number(attempt.amount).toLocaleString()} sats`;
    panel.hidden = !validInvoice();
    retry.hidden = true;
    if (invoice?.status === "paid") {
      qr.removeAttribute("src");
      setTipStatus(status, contribution ? (fundingPending() ? "Contribution received. Updating the funding goal…" : "Contribution received. Thank you for supporting this story.") : "Tip received. Thank you for supporting this story.", "success");
      payButton.textContent = contribution ? "Contribute again with Lightning" : "Tip again with Lightning";
      if (!fundingPending()) { try { sessionStorage.removeItem(storageKey); } catch (_) {} }
      stopTimers();
      refreshTipTotals();
      refreshFunding();
      return;
    }
    if (validInvoice()) {
      const src = `/api/tips/${encodeURIComponent(invoice.id)}/qr`;
      if (qr.getAttribute("src") !== src) qr.src = src;
      walletLink.href = `lightning:${invoice.payment_request}`;
      invoiceText.textContent = invoice.payment_request;
      walletButton.hidden = !lightningProvider();
      setTipStatus(status, "Scan with your Lightning wallet.");
      updateClock();
    } else if (invoice?.status === "expired" || invoice?.status === "failed" || invoice?.status === "unpaid") {
      setTipStatus(status, invoice.status === "failed" ? "This payment could not be completed." : "This invoice has expired.");
      retry.textContent = "Create new invoice";
      retry.hidden = false;
    } else {
      setTipStatus(status, invoice?.status === "creating"
        ? "Waiting for the payment service. You can close this window and check again."
        : "Preparing your Lightning invoice…");
    }
  }
  async function poll() {
    if (!dialog.open || !attempt?.id || polling) return;
    polling = true;
    const current = attempt;
    try {
      const response = await fetch(`/api/tips/${encodeURIComponent(current.id)}`, {headers:{Accept:"application/json"},credentials:"same-origin",cache:"no-store"});
      if (!response.ok) throw new Error(await tipResponseError(response, "Could not check payment. Your invoice has not changed."));
      const next = await response.json();
      if (attempt !== current) return;
      if (next.id !== current.id || (next.amount_sats && next.amount_sats !== current.amount)) throw new Error("The payment details did not match. Please try checking again.");
      invoice = next;
      render();
    } catch (error) {
      if (attempt !== current) return;
      updateClock();
      setTipStatus(status, error.message || "Could not check payment. Please check again.", "error");
      retry.textContent = "Check payment";
      retry.hidden = false;
    } finally { polling = false; schedule(); }
  }
  async function create() {
    if (busy) return;
    busy = true;
    const current = attempt;
    retry.hidden = true;
    render();
    try {
      const response = await fetch(widget.dataset.tipEndpoint, {
        method:"POST",credentials:"same-origin",
        headers:{Accept:"application/json","Content-Type":"application/json","Idempotency-Key":current.key},
        body:JSON.stringify({amount_sats:current.amount})
      });
      if (!response.ok) throw new Error(await tipResponseError(response, "Could not prepare the invoice. Retry to check the same payment attempt."));
      const next = await response.json();
      if (attempt !== current) return;
      if (!next.id || next.amount_sats !== current.amount) throw new Error("The payment service returned incomplete details.");
      current.id = next.id;
      saveAttempt();
      invoice = next;
      render();
      schedule();
    } catch (error) {
      if (attempt !== current) return;
      setTipStatus(status, error.message || "Could not prepare the invoice.", "error");
      retry.textContent = "Try again";
      retry.hidden = false;
    } finally { busy = false; }
  }
  amountButtons.forEach(button => button.addEventListener("click", () => {
    selectedAmount = Number(button.dataset.tipAmount);
    customAmount.value = "";
    amountButtons.forEach(candidate => candidate.setAttribute("aria-pressed", String(candidate === button)));
  }));
  customAmount.addEventListener("input", () => amountButtons.forEach(button => button.setAttribute("aria-pressed", "false")));
  payButton.addEventListener("click", () => {
    const amount = customAmount.value === "" ? selectedAmount : Number(customAmount.value);
    if (!Number.isSafeInteger(amount) || amount < 21 || amount > 1000000) {
      customAmount.setCustomValidity("Choose between 21 and 1,000,000 sats.");
      customAmount.reportValidity();
      return;
    }
    customAmount.setCustomValidity("");
    if (!attempt || (!busy && (attempt.amount !== amount || terminal()))) {
      attempt = {key:tipIdempotencyKey(),amount};
      invoice = null;
      saveAttempt();
    }
    if (picker) picker.hidden = true;
    openTipDialog();
    render();
    clearInterval(clockTimer);
    clockTimer = setInterval(updateClock, 1000);
    if (attempt.id) poll(); else create();
  });
  document.querySelectorAll("[data-tip-open]").forEach(button => button.addEventListener("click", () => {
    if (!picker || busy || (attempt?.id && !terminal())) { payButton.click(); return; }
    stopTimers();
    picker.hidden = false;
    picker.querySelector("[data-tip-picker-amount]").value = customAmount.value || selectedAmount;
    panel.hidden = true;
    retry.hidden = true;
    total.textContent = "";
    status.textContent = "";
    openTipDialog();
  }));
  if (picker) {
    picker.querySelectorAll("[data-tip-preset]").forEach(button => button.addEventListener("click", () => {
      picker.querySelector("[data-tip-picker-amount]").value = button.dataset.tipPreset;
    }));
    picker.addEventListener("submit", event => {
      event.preventDefault();
      if (!picker.reportValidity()) return;
      customAmount.value = picker.querySelector("[data-tip-picker-amount]").value;
      amountButtons.forEach(button => button.setAttribute("aria-pressed", "false"));
      payButton.click();
    });
  }
  retry.addEventListener("click", () => {
    if (retry.textContent === "Create new invoice") {
      attempt = {key:tipIdempotencyKey(),amount:attempt.amount};
      invoice = null;
      saveAttempt();
      create();
    } else if (attempt?.id) poll(); else create();
  });
  widget.querySelector("[data-tip-close]").addEventListener("click", () => dialog.close());
  dialog.addEventListener("close", () => {
    stopTimers();
    unlockPageScroll();
    if (fundingUnlocked) window.location.reload();
  });
  qr.addEventListener("error", () => setTipStatus(status, "The QR code could not load. Open your wallet or copy the invoice below.", "error"));
  copyButton.addEventListener("click", async () => {
    if (!validInvoice()) return;
    try {
      await navigator.clipboard.writeText(invoice.payment_request);
      copyButton.textContent = "Invoice copied";
      setTimeout(() => { copyButton.textContent = "Copy invoice"; }, 1600);
    } catch (_) { setTipStatus(status, "Select the invoice text below to copy it manually.", "error"); }
  });
  walletButton.addEventListener("click", async () => {
    const provider = lightningProvider();
    if (!provider || !validInvoice()) return;
    const current = attempt, paymentRequest = invoice.payment_request;
    walletButton.disabled = true;
    try {
      await provider.enable();
      if (attempt !== current || !validInvoice() || invoice.payment_request !== paymentRequest) throw new Error("Invoice changed");
      await provider.sendPayment(paymentRequest);
      if (attempt !== current) return;
      setTipStatus(status, "Checking payment confirmation…");
      await poll();
    } catch (_) {
      if (attempt === current) setTipStatus(status, "Wallet payment was not completed. You can still scan the QR code or copy the invoice.", "error");
    }
    finally { walletButton.disabled = false; }
  });
}

function lightningProvider() {
  return window.webln || window.alby?.webln || null;
}

function tipIdempotencyKey() {
  const suffix = window.crypto?.randomUUID ? window.crypto.randomUUID() : `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  return `insider-tip:${suffix}`;
}

function setTipStatus(element, message, state = "") {
  element.className = "tip-status" + (state ? ` tip-status--${state}` : "");
  element.textContent = message;
}

async function tipResponseError(response, fallback) {
  try {
    const payload = await response.json();
    return payload.error || fallback;
  } catch (_) {
    return fallback;
  }
}

// Preview or export the current draft without saving or changing its workflow.
(() => {
 const editor=document.querySelector('[data-markdown-editor]');
 const tabs=document.querySelector('[data-composer-tabs]');
 if (!editor || !tabs) return;
 const write=tabs.querySelector('[data-composer-write]');
 const preview=tabs.querySelector('[data-composer-preview]');
 const documentTab=tabs.querySelector('[data-composer-document]');
 const tabButtons=[write,preview,documentTab];
 const panel=document.getElementById('composer-preview');
 const writePanel=document.getElementById('composer-write-panel');
 const documentPanel=document.getElementById('composer-document');
 const source=documentPanel.querySelector('[data-document-source]');
 const sourceStatus=documentPanel.querySelector('[data-document-status]');
 const copy=documentPanel.querySelector('[data-document-copy]');
 const download=documentPanel.querySelector('[data-document-download]');
 const controls=document.querySelector('.asset-controls');
 const writeHelp=document.querySelector('.editor-canvas > .asset-help');
 let generation=0;
 let active=write;
 let documentGeneration=0,documentRequest,refreshTimer,documentData,documentForm;
 tabs.hidden=false;
 function invalidateDocument() {
  clearTimeout(refreshTimer);
  documentGeneration++;
  documentRequest?.abort();
  documentData=null;documentForm=null;
  source.value='';copy.disabled=true;download.disabled=true;
  documentPanel.removeAttribute('aria-busy');
 }
 function select(tab) {
  generation++;
  invalidateDocument();
  active=tab;
  tabButtons.forEach(button=>{
   button.setAttribute('aria-selected',String(button===tab));
   button.tabIndex=button===tab ? 0 : -1;
  });
  writePanel.hidden=tab!==write;panel.hidden=tab!==preview;documentPanel.hidden=tab!==documentTab;
  if (controls) controls.hidden=tab!==write;
  if (writeHelp) writeHelp.hidden=tab!==write;
  return generation;
 }
 write.addEventListener('click',()=>{select(write);});
 preview.addEventListener('click',async()=>{
  const current=select(preview);
  panel.textContent='Rendering preview…';panel.setAttribute('aria-busy','true');
  try {
   const response=await fetch('/studio/markdown/preview',{method:'POST',redirect:'error',headers:{'Content-Type':'application/json','X-CSRF-Token':editor.form.elements.csrf.value,'X-Insider-Publication':editor.form.dataset.publicationId||''},body:JSON.stringify({markdown:editor.value})});
   if (!response.ok) throw new Error('Preview could not be loaded. Your writing is unchanged. Return to Write, then try Preview again.');
   const result=await response.json();
   if (typeof result.html!=='string') throw new Error('Invalid preview response.');
   if (current!==generation) return;
   // HTML comes exclusively from the authenticated, sanitized article renderer.
   panel.innerHTML=result.html;
   if (!panel.textContent.trim() && !panel.children.length) panel.textContent='Nothing to preview yet.';
  } catch(error) {
   if (current===generation) panel.textContent=error.message || 'Unable to load preview. Your writing is unchanged.';
  } finally {if(current===generation) panel.removeAttribute('aria-busy');}
 });
 function formSnapshot() {
  return new URLSearchParams(new FormData(editor.form)).toString();
 }
 async function loadDocument() {
  invalidateDocument();
  const current=documentGeneration;
  const body=formSnapshot();
  documentRequest=new AbortController();
  sourceStatus.textContent='Preparing Markdown…';
  documentPanel.setAttribute('aria-busy','true');
  try {
   const id=editor.form.dataset.publicationId;
   const endpoint=id ? `/studio/articles/${encodeURIComponent(id)}/source.md` : '/studio/articles/source.md';
   const response=await fetch(endpoint,{method:'POST',redirect:'error',signal:documentRequest.signal,headers:{'Content-Type':'application/x-www-form-urlencoded','X-CSRF-Token':editor.form.elements.csrf.value},body});
   if (!response.ok) throw new Error(await tipResponseError(response,'Could not prepare Markdown. Return to Write and try again.'));
   const result=await response.json();
   if (typeof result.markdown!=='string' || typeof result.filename!=='string') throw new Error('Invalid Markdown response.');
   if (current!==documentGeneration || active!==documentTab) return null;
   // An upload or another control may have changed the form while exporting.
   if (body!==formSnapshot()) return loadDocument();
   documentData=result;documentForm=body;source.value=result.markdown;
   copy.disabled=false;download.disabled=false;
   sourceStatus.textContent='Ready to copy or download.';
   return result;
  } catch(error) {
   if (current===documentGeneration && error.name!=='AbortError') sourceStatus.textContent=error.message || 'Could not prepare Markdown.';
   return null;
  } finally {if(current===documentGeneration) documentPanel.removeAttribute('aria-busy');}
 }
 async function currentDocument() {
  return documentData && documentForm===formSnapshot() ? documentData : loadDocument();
 }
 documentTab.addEventListener('click',()=>{select(documentTab);loadDocument();});
 function updateDocument() {
  if (active!==documentTab) return;
  invalidateDocument();
  sourceStatus.textContent='Updating Markdown…';
  refreshTimer=setTimeout(loadDocument,300);
 }
 const editorShell=editor.closest('.editor-shell');
 const updateFromField=event=>{if(event.target.form===editor.form) updateDocument();};
 editorShell.addEventListener('input',updateFromField);
 editorShell.addEventListener('change',updateFromField);
 copy.addEventListener('click',async()=>{
  const result=await currentDocument();
  if (!result) return;
  const current=documentGeneration;
  let copyTimeout;
  sourceStatus.textContent='Copying…';
  try {
   await Promise.race([
    navigator.clipboard.writeText(result.markdown),
    new Promise((_,reject)=>{copyTimeout=setTimeout(()=>reject(new Error('Clipboard unavailable')),2000);})
   ]);
   if (current===documentGeneration) sourceStatus.textContent='Complete Markdown copied.';
  } catch (_) {
   if (current!==documentGeneration) return;
   source.focus();source.select();
   sourceStatus.textContent='Document selected. Press ⌘C or Ctrl+C to copy.';
  } finally {clearTimeout(copyTimeout);}
 });
 download.addEventListener('click',async()=>{
  const result=await currentDocument();
  if (!result) return;
  const file=URL.createObjectURL(new Blob([result.markdown],{type:'text/markdown;charset=utf-8'}));
  const link=document.createElement('a');
  link.href=file;link.download=result.filename;document.body.append(link);link.click();link.remove();
  setTimeout(()=>URL.revokeObjectURL(file),1000);
  sourceStatus.textContent=`Downloaded ${result.filename}.`;
 });
 tabs.addEventListener('keydown',(event)=>{
  if (!['ArrowLeft','ArrowRight','Home','End'].includes(event.key)) return;
  event.preventDefault();
  const index=tabButtons.indexOf(document.activeElement);
  const next=event.key==='Home' ? write : event.key==='End' ? documentTab : tabButtons[(index+(event.key==='ArrowRight' ? 1 : tabButtons.length-1))%tabButtons.length];
  next.focus();next.click();
 });
 // Keep native required-field validation usable while the textarea is hidden.
 editor.addEventListener('invalid',()=>{select(write);editor.focus();});
})();

document.querySelector('[data-print-receipt]')?.addEventListener('click', () => window.print());

// Keep contributor selection local; no identity data is sent while filtering.
document.querySelectorAll('[data-contributor-filter]').forEach(input => {
  input.addEventListener('input', () => {
    const panel = input.closest('.contributor-settings');
    const query = input.value.trim().toLocaleLowerCase();
    let matches = 0;
    panel.querySelectorAll('[data-contributor-option]').forEach(option => {
      option.hidden = !option.textContent.toLocaleLowerCase().includes(query);
      if (!option.hidden) matches++;
    });
    panel.querySelector('[data-contributor-empty]').hidden = matches !== 0;
  });
  input.addEventListener('keydown', event => { if (event.key === 'Enter') event.preventDefault(); });
});

const youtubeOption = document.querySelector("[data-youtube-option]");
function syncYouTubeOption() {
  if (!youtubeOption || !publicationKind) return;
  youtubeOption.hidden = publicationKind.value !== "video";
  if (youtubeOption.hidden) youtubeOption.querySelector("input").checked = false;
}
publicationKind?.addEventListener("change", syncYouTubeOption);
syncYouTubeOption();

const podcastFields = document.querySelector("[data-podcast-fields]");
function syncPodcastFields() { if (podcastFields && publicationKind) podcastFields.hidden = publicationKind.value !== "podcast"; }
publicationKind?.addEventListener("change", syncPodcastFields);
syncPodcastFields();
document.querySelectorAll('[data-copy-benefit]').forEach(button => {
  button.addEventListener('click', async () => {
    try { await navigator.clipboard.writeText(button.dataset.copyBenefit); button.textContent = 'Copied'; }
    catch (_) { button.textContent = 'Select and copy the code'; }
  });
});

// Keep the initials visible if a public profile image is missing or removed.
(() => {
  const hideFailedAvatar = (image) => {
    if (image instanceof HTMLImageElement && image.matches('[data-author-avatar]')) image.remove();
  };
  document.addEventListener('error', (event) => hideFailedAvatar(event.target), true);
  document.querySelectorAll('[data-author-avatar]').forEach((image) => {
    if (image.complete && image.naturalWidth === 0) hideFailedAvatar(image);
  });
})();
