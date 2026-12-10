// The native details menu also works before JavaScript loads.
document.querySelectorAll('[data-gift-checkout]').forEach(form => {
  const quantity = form.elements.quantity;
  const custom = form.elements.custom_quantity;
  const buyer = form.elements.include_buyer;
  const update = () => {
    const isCustom = quantity.value === 'custom';
    form.querySelector('[data-gift-custom]').hidden = !isCustom;
    custom.disabled = !isCustom;
    const count = Number(isCustom ? custom.value : quantity.value);
    const valid = Number.isInteger(count) && count >= 1 && count <= 1000;
    form.querySelector('[data-gift-total]').textContent = valid
      ? new Intl.NumberFormat('en-US', {style: 'currency', currency: 'USD'}).format((count + (buyer?.checked ? 1 : 0)) * 2.10)
      : 'Choose 1–1,000 reads';
  };
  form.addEventListener('input', update);
  form.addEventListener('change', update);
  update();
});
document.querySelectorAll('[data-gift-copy]').forEach(button => {
  button.addEventListener('click', async () => {
    const panel = button.closest('.gift-link-panel');
    const input = panel.querySelector('input[readonly]');
    const status = panel.querySelector('[data-gift-copy-status]');
    try {
      await navigator.clipboard.writeText(input.value);
      status.textContent = 'Link copied. Ready to share.';
    } catch {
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

document.querySelectorAll("[data-nostr-signing-panel]").forEach((panel) => {
  const activeStates = new Set(["requesting", "awaiting_approval"]);
  if (!activeStates.has(panel.dataset.state)) return;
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
        window.location.reload();
      }
    } catch (_) {
      // A transient poll failure does not cancel the server-side signing request.
    }
  }, 2000);
});

const assetInput = document.querySelector("[data-asset-input]");
const assetButton = document.querySelector("[data-asset-button]");
const markdownEditor = document.querySelector("[data-markdown-editor]");
const editorStatus = document.querySelector("[data-editor-status]");
const previewBreakButton = document.querySelector("[data-preview-break]");
const xEmbedButton = document.querySelector("[data-x-embed]");
const youtubeEmbedButton = document.querySelector("[data-youtube-embed]");
const publicationKind = document.querySelector('[name="kind"]');
const primaryMedia = document.querySelector("[data-primary-media]");
const mediaURL = document.querySelector("[data-media-url]");
const mediaType = document.querySelector("[data-media-type]");
const mediaBytes = document.querySelector("[data-media-bytes]");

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

if (assetInput && assetButton && markdownEditor && editorStatus) {
  const csrf = document.querySelector('.editor-form input[name="csrf"]')?.value || "";

  assetButton.addEventListener("click", () => assetInput.click());
  assetInput.addEventListener("change", () => uploadAssets(Array.from(assetInput.files || [])));
  const podcastAudioInput = document.querySelector("[data-podcast-audio-input]");
  const podcastAudioButton = document.querySelector("[data-podcast-audio-button]");
  const podcastAudioStatus = document.querySelector("[data-podcast-upload-status]");
  podcastAudioButton?.addEventListener("click", () => podcastAudioInput.click());
  podcastAudioInput?.addEventListener("change", () => uploadAssets(Array.from(podcastAudioInput.files || []), true));

  markdownEditor.addEventListener("dragover", (event) => {
    if (!event.dataTransfer?.types.includes("Files")) return;
    event.preventDefault();
    markdownEditor.classList.add("markdown-input--drop");
  });
  markdownEditor.addEventListener("dragleave", () => markdownEditor.classList.remove("markdown-input--drop"));
  markdownEditor.addEventListener("drop", (event) => {
    markdownEditor.classList.remove("markdown-input--drop");
    if (!event.dataTransfer?.files.length) return;
    event.preventDefault();
    uploadAssets(Array.from(event.dataTransfer.files));
  });

  async function uploadAssets(files, episodeAudio = false) {
    if (!files.length) return;
    const statuses = [editorStatus, ...(episodeAudio && podcastAudioStatus ? [podcastAudioStatus] : [])];
    const status = (message, state = "") => statuses.forEach(element => {
      element.className = `asset-status${state ? ` asset-status--${state}` : ""}`;
      element.textContent = message;
    });
    assetButton.disabled = true;
    if (podcastAudioButton) podcastAudioButton.disabled = true;
    try {
      for (let index = 0; index < files.length; index += 1) {
        const file = files[index];
        status(`Uploading ${index + 1} of ${files.length}: ${file.name}`);
        const prepared = await prepareUpload(file);
        const headers = new Headers(prepared.headers || {});
        if (!prepared.direct) { headers.set("X-CSRF-Token", csrf); headers.set("X-Insider-Publication", markdownEditor.form.dataset.publicationId || ""); }
        const uploaded = await fetch(prepared.upload_url, {
          method: prepared.method || "PUT",
          headers,
          body: file,
          credentials: prepared.direct ? "omit" : "same-origin"
        });
        if (!uploaded.ok) throw new Error(await responseError(uploaded, `Upload failed for ${file.name}`));
        if (!episodeAudio) insertMarkdown(prepared.markdown);
        await populatePrimaryMedia(prepared, file, episodeAudio);
      }
      status(episodeAudio ? "Episode audio uploaded. Save the draft to keep these changes." : files.length === 1 ? "File uploaded and added to the story." : `${files.length} files uploaded and added to the story.`, "success");
    } catch (error) {
      status(error.message || "The upload failed.", "error");
    } finally {
      assetButton.disabled = false;
      if (podcastAudioButton) podcastAudioButton.disabled = false;
      if (podcastAudioInput) podcastAudioInput.value = "";
      assetInput.value = "";
      if (episodeAudio) podcastAudioButton?.focus({preventScroll: true});
      else markdownEditor.focus();
    }
  }

  async function populatePrimaryMedia(prepared, file, replace = false) {
    if (!publicationKind || !mediaURL || !mediaType || !mediaBytes) return;
    const matchesPublication = (prepared.kind === "video" && publicationKind.value === "video") || (prepared.kind === "audio" && publicationKind.value === "podcast");
    if (!matchesPublication || (mediaURL.value && !replace)) return;
    mediaURL.value = prepared.public_url;
    mediaType.value = file.type || contentTypeFromName(file.name);
    if (mediaType.value === "audio/x-m4a") mediaType.value = "audio/mp4";
    mediaBytes.value = String(file.size);
    if (primaryMedia) primaryMedia.open = true;
    const durationInput = document.querySelector("[data-media-duration]");
    if (durationInput) {
      durationInput.value = "";
      const duration = await localMediaDuration(file, prepared.kind);
      if (duration !== null) durationInput.value = `${duration}s`;
      durationInput.dispatchEvent(new Event("input", {bubbles: true}));
    }
    mediaURL.dispatchEvent(new Event("input", {bubbles: true}));
  }

  function localMediaDuration(file, kind) {
    return new Promise(resolve => {
      const media = document.createElement(kind === "video" ? "video" : "audio");
      const objectURL = URL.createObjectURL(file);
      let finished = false;
      const finish = value => { if (finished) return; finished = true; clearTimeout(timer); URL.revokeObjectURL(objectURL); media.removeAttribute("src"); media.load(); resolve(value); };
      const timer = setTimeout(() => finish(null), 5000);
      media.preload = "metadata";
      media.onloadedmetadata = () => finish(Number.isFinite(media.duration) && media.duration > 0 ? Math.round(media.duration) : null);
      media.onerror = () => finish(null);
      media.src = objectURL;
    });
  }

  async function prepareUpload(file) {
    const response = await fetch("/studio/assets/prepare", {
      method: "POST",
      credentials: "same-origin",
      headers: {"Content-Type": "application/json", "X-CSRF-Token": csrf, "X-Insider-Publication": markdownEditor.form.dataset.publicationId || ""},
      body: JSON.stringify({
        name: file.name,
        content_type: file.type || contentTypeFromName(file.name),
        size: file.size,
        alt: readableName(file.name)
      })
    });
    if (!response.ok) throw new Error(await responseError(response, `Could not prepare ${file.name}`));
    return response.json();
  }

  async function responseError(response, fallback) {
    try {
      const payload = await response.json();
      return payload.error || fallback;
    } catch (_) {
      return fallback;
    }
  }

  function readableName(name) {
    return name.replace(/\.[^.]+$/, "").replace(/[-_]+/g, " ").trim();
  }

  function contentTypeFromName(name) {
    const extension = name.toLowerCase().split(".").pop();
    return ({
      jpg: "image/jpeg", jpeg: "image/jpeg", png: "image/png", gif: "image/gif", webp: "image/webp", avif: "image/avif",
      mp4: "video/mp4", m4v: "video/mp4", webm: "video/webm", mov: "video/quicktime",
      mp3: "audio/mpeg", m4a: "audio/mp4", ogg: "audio/ogg", oga: "audio/ogg", wav: "audio/wav",
      pdf: "application/pdf", zip: "application/zip", txt: "text/plain", md: "text/plain"
    })[extension] || "application/octet-stream";
  }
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

document.querySelectorAll("[data-tip-widget]").forEach(setupTipWidget);

function setupTipWidget(widget) {
  const amountButtons = Array.from(widget.querySelectorAll("[data-tip-amount]"));
  const customAmount = widget.querySelector("[data-tip-custom]");
  const payButton = widget.querySelector("[data-tip-pay]");
  const providerNote = widget.querySelector("[data-tip-provider]");
  const invoicePanel = widget.querySelector("[data-tip-invoice]");
  const walletLink = widget.querySelector("[data-tip-wallet]");
  const copyButton = widget.querySelector("[data-tip-copy]");
  const invoiceText = widget.querySelector("[data-tip-request]");
  const status = widget.querySelector("[data-tip-status]");
  let selectedAmount = 1000;
  let activeInvoice = null;
  let paymentInFlight = false;

  const detectedProvider = lightningProvider();
  providerNote.textContent = detectedProvider
    ? "WebLN wallet detected · one-click tipping ready"
    : "No WebLN wallet detected · invoice and wallet link available";
  providerNote.classList.toggle("tip-provider--ready", Boolean(detectedProvider));

  amountButtons.forEach((button) => {
    button.addEventListener("click", () => {
      selectedAmount = Number(button.dataset.tipAmount);
      customAmount.value = "";
      amountButtons.forEach((candidate) => candidate.setAttribute("aria-pressed", String(candidate === button)));
    });
  });

  customAmount.addEventListener("input", () => {
    amountButtons.forEach((button) => button.setAttribute("aria-pressed", "false"));
  });

  copyButton.addEventListener("click", async () => {
    if (!activeInvoice) return;
    try {
      await navigator.clipboard.writeText(activeInvoice.payment_request);
      copyButton.textContent = "Invoice copied";
      window.setTimeout(() => { copyButton.textContent = "Copy invoice"; }, 1600);
    } catch (_) {
      setTipStatus(status, "Could not access the clipboard. Expand the invoice and copy it manually.", "error");
    }
  });

  payButton.addEventListener("click", async () => {
    if (paymentInFlight) return;
    const amount = customAmount.value === "" ? selectedAmount : Number(customAmount.value);
    if (!Number.isSafeInteger(amount) || amount < 21 || amount > 1000000) {
      setTipStatus(status, "Choose an amount between 21 and 1,000,000 sats.", "error");
      customAmount.focus();
      return;
    }

    paymentInFlight = true;
    payButton.disabled = true;
    invoicePanel.hidden = true;
    setTipStatus(status, "Creating a fresh Lightning invoice…");
    try {
      const response = await fetch(widget.dataset.tipEndpoint, {
        method: "POST",
        credentials: "same-origin",
        headers: {
          "Accept": "application/json",
          "Content-Type": "application/json",
          "Idempotency-Key": tipIdempotencyKey()
        },
        body: JSON.stringify({amount_sats: amount})
      });
      if (!response.ok) throw new Error(await tipResponseError(response, "Could not create a Lightning invoice."));
      activeInvoice = await response.json();
      if (!activeInvoice.id || !activeInvoice.payment_request || !activeInvoice.lightning_uri) throw new Error("The payment service returned an incomplete invoice.");

      walletLink.href = activeInvoice.lightning_uri;
      invoiceText.textContent = activeInvoice.payment_request;
      invoicePanel.hidden = false;

      const provider = lightningProvider();
      if (provider) {
        setTipStatus(status, "Confirm the payment in your Lightning wallet.");
        await provider.enable();
        await provider.sendPayment(activeInvoice.payment_request);
        setTipStatus(status, "Payment sent. Verifying settlement…");
      } else {
        setTipStatus(status, "Invoice ready. Open your wallet or copy the invoice.");
      }

      const settled = await waitForTipSettlement(activeInvoice);
      if (settled === "paid") {
        widget.classList.add("article-support--paid");
        setTipStatus(status, "Payment settled. Thank you for supporting this story.", "success");
        payButton.textContent = "✓ Tip received";
        return;
      }
      if (settled === "expired") throw new Error("That invoice expired before it settled. Create a new one to try again.");
      if (settled === "failed") throw new Error("The payment did not settle. Your wallet can confirm whether funds moved.");
      setTipStatus(status, "Settlement is still pending. This page will only mark the tip paid after bitcoin++ confirms it.");
    } catch (error) {
      const message = error?.message || "The Lightning payment could not be completed.";
      const rejected = /reject|denied|cancel/i.test(message);
      setTipStatus(status, rejected ? "Payment was not approved. The invoice is still available below." : message, "error");
    } finally {
      paymentInFlight = false;
      if (!widget.classList.contains("article-support--paid")) payButton.disabled = false;
    }
  });
}

function lightningProvider() {
  return window.webln || window.alby?.webln || null;
}

function tipIdempotencyKey() {
  const suffix = window.crypto?.randomUUID ? window.crypto.randomUUID() : `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  return `insider-tip:${suffix}`;
}

async function waitForTipSettlement(invoice) {
  const expiresAt = Date.parse(invoice.expires_at);
  const deadline = Math.min(Number.isFinite(expiresAt) ? expiresAt : Date.now() + 60000, Date.now() + 60000);
  while (Date.now() < deadline) {
    await new Promise((resolve) => window.setTimeout(resolve, 1500));
    try {
      const response = await fetch(`/api/tips/${encodeURIComponent(invoice.id)}`, {headers: {"Accept": "application/json"}, credentials: "same-origin"});
      if (!response.ok) continue;
      const result = await response.json();
      if (["paid", "expired", "failed"].includes(result.status)) return result.status;
    } catch (_) {
      // A transient status failure should not turn a successfully sent payment into a false failure.
    }
  }
  return "unpaid";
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
