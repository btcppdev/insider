(() => {
  const form = document.querySelector("#publication-editor");
  if (!form) return;
  const find = name => document.querySelector(`[data-${name}]`);
  const editor = find("markdown-editor");
  const kind = form.elements.namedItem("kind");
  const coverURL = find("cover-url");
  const coverAlt = find("cover-alt");
  const xCoverPosition = find("x-cover-position");
  const mediaURL = find("media-url");
  const channels = ["asset", "cover", "media"];
  let busy = false;

  const changed = input => input?.dispatchEvent(new Event("input", {bubbles: true}));
  const setStatus = (channel, message, state = "") => {
    const element = find(channel === "asset" ? "editor-status" : `${channel}-status`);
    if (!element) return;
    element.className = `asset-status${state ? ` asset-status--${state}` : ""}`;
    element.textContent = message;
  };

  function refreshCover() {
    const url = coverURL?.value.trim();
    const preview = find("cover-preview");
    if (!preview) return;
    preview.hidden = !url;
    if (url) preview.src = url;
    else preview.removeAttribute("src");
    preview.alt = coverAlt.value || "Cover preview";
    find("cover-empty").hidden = Boolean(url);
    find("cover-remove").hidden = !url;
    const button = find("cover-button");
    if (button) button.textContent = url ? "Replace cover" : "Upload cover";
    refreshXCover();
  }

  function refreshXCover() {
    const section = find("x-cover-crop");
    const preview = find("x-cover-preview");
    if (!section || !preview) return;
    const url = coverURL?.value.trim();
    const format = form.elements.namedItem("x_format");
    const nostr = form.querySelector('input[name="destinations"][value="nostr"]') || document.querySelector('input[form="publication-editor"][name="destinations"][value="nostr"]');
    section.hidden = !url || (format?.value !== "article" && !nostr?.checked);
    if (url) preview.src = url;
    else preview.removeAttribute("src");
    preview.style.objectPosition = ({bottom: "50% 100%", top: "50% 0%", left: "0% 50%", right: "100% 50%"})[xCoverPosition?.value] || "50% 50%";
  }

  function refreshMedia() {
    const section = find("primary-media");
    if (!section) return;
    const video = kind.value === "video";
    section.hidden = !video && kind.value !== "podcast";
    find("media-heading").textContent = video ? "Video" : "Episode audio";
    const url = mediaURL.value.trim();
    let name = "No file attached";
    if (url) {
      try { name = decodeURIComponent(new URL(url, location.href).pathname.split("/").pop()) || "Media attached"; }
      catch (_) { name = "Media attached"; }
    }
    find("media-name").textContent = name;
    find("media-remove").hidden = !url;
    const input = find("media-input");
    if (input) input.accept = video ? ".mp4,.m4v,.webm,.mov" : ".mp3,.m4a";
    const button = find("media-button");
    if (button) button.textContent = url ? "Replace file" : `Upload ${video ? "video" : "audio"}`;
  }

  coverURL?.addEventListener("input", refreshCover);
  coverAlt?.addEventListener("input", refreshCover);
  xCoverPosition?.addEventListener("change", refreshXCover);
  form.elements.namedItem("x_format")?.addEventListener("change", refreshXCover);
  document.querySelectorAll('input[name="destinations"]').forEach(input => input.addEventListener("change", refreshXCover));
  mediaURL?.addEventListener("input", refreshMedia);
  kind?.addEventListener("change", refreshMedia);
  find("cover-remove")?.addEventListener("click", () => {
    if (busy) return;
    coverURL.value = "";
    coverAlt.value = "";
    changed(coverURL);
    changed(coverAlt);
    setStatus("cover", "Cover removed. Save to keep this change.");
  });
  find("media-remove")?.addEventListener("click", () => {
    if (busy) return;
    for (const name of ["url", "type", "bytes", "duration"]) {
      const input = find(`media-${name}`);
      input.value = "";
      changed(input);
    }
    setStatus("media", "File removed. Save to keep this change.");
  });
  refreshCover();
  refreshMedia();

  for (const channel of channels) {
    const input = find(`${channel}-input`);
    find(`${channel}-button`)?.addEventListener("click", () => input.click());
    input?.addEventListener("change", () => upload(Array.from(input.files || []), channel));
  }
  editor?.addEventListener("dragover", event => {
    if (!find("asset-input") || !event.dataTransfer?.types.includes("Files")) return;
    event.preventDefault();
    editor.classList.add("markdown-input--drop");
  });
  editor?.addEventListener("dragleave", () => editor.classList.remove("markdown-input--drop"));
  editor?.addEventListener("drop", event => {
    editor.classList.remove("markdown-input--drop");
    if (!find("asset-input") || !event.dataTransfer?.files.length) return;
    event.preventDefault();
    upload(Array.from(event.dataTransfer.files), "asset");
  });
  form.addEventListener("submit", event => {
    if (!busy) return;
    event.preventDefault();
    event.stopImmediatePropagation();
  }, true);
  window.addEventListener("beforeunload", event => {
    if (!busy) return;
    event.preventDefault();
    event.returnValue = "";
  });

  async function upload(files, channel) {
    if (!files.length || busy) return;
    busy = true;
    // Include form-associated save buttons outside the editor, and preserve locks.
    const controls = [...new Set([
      ...Array.from(form.elements).filter(el => el.type === "submit"), kind,
      ...channels.flatMap(name => [find(`${name}-button`), find(`${name}-remove`), find(`${name}-input`)]),
      coverURL, coverAlt, ...["url", "type", "bytes", "duration"].map(name => find(`media-${name}`))
    ].filter(Boolean))].map(el => [el, el.disabled]);
    controls.forEach(([el]) => { el.disabled = true; });
    try {
      for (const file of files) {
        const type = contentType(file);
        if (channel === "cover" && !type.startsWith("image/")) throw new Error("Choose a JPG, PNG, GIF, WebP or AVIF image.");
        if (channel === "media" && !(kind.value === "video" ? type.startsWith("video/") : ["audio/mpeg", "audio/mp4"].includes(type))) {
          throw new Error(kind.value === "video" ? "Choose an MP4, WebM or MOV video." : "Choose an MP3 or M4A audio file.");
        }
        setStatus(channel, `Uploading ${file.name}…`);
        const csrf = form.elements.namedItem("csrf").value;
        const auth = {"X-CSRF-Token": csrf, "X-Insider-Publication": form.dataset.publicationId || ""};
        const response = await fetch("/studio/assets/prepare", {
          method: "POST", credentials: "same-origin",
          headers: {...auth, "Content-Type": "application/json"},
          body: JSON.stringify({name: file.name, content_type: type, size: file.size, alt: file.name.replace(/\.[^.]+$/, "").replace(/[-_]+/g, " ")})
        });
        if (!response.ok) throw new Error(await responseError(response, "Could not prepare the upload."));
        const prepared = await response.json();
        const uploaded = await fetch(prepared.upload_url, {
          method: prepared.method || "PUT", body: file,
          headers: {...prepared.headers, ...(prepared.direct ? {} : auth)},
          credentials: prepared.direct ? "omit" : "same-origin"
        });
        if (!uploaded.ok) throw new Error(await responseError(uploaded, `Upload failed for ${file.name}.`));
        if (channel === "cover") {
          coverURL.value = prepared.public_url;
          changed(coverURL);
        } else {
          if (channel === "asset") insertMarkdown(editor, prepared.markdown);
          const matches = (prepared.kind === "video" && kind.value === "video") || (prepared.kind === "audio" && kind.value === "podcast");
          if (matches && (channel === "media" || !mediaURL.value)) {
            const duration = await mediaDuration(file, prepared.kind);
            const values = {url: prepared.public_url, type, bytes: String(file.size), duration: duration === null ? "" : `${duration}s`};
            for (const [name, value] of Object.entries(values)) {
              const input = find(`media-${name}`);
              input.value = value;
              changed(input);
            }
          }
        }
      }
      setStatus(channel, `${channel === "cover" ? "Cover uploaded" : channel === "media" ? "File attached" : "Files added to the story"}. Save to keep these changes.`, "success");
    } catch (error) {
      setStatus(channel, error.message || "The upload failed. Try again.", "error");
    } finally {
      controls.forEach(([el, disabled]) => { el.disabled = disabled; });
      channels.forEach(name => { const input = find(`${name}-input`); if (input) input.value = ""; });
      busy = false;
    }
  }

  function mediaDuration(file, kind) {
    return new Promise(resolve => {
      const media = document.createElement(kind === "video" ? "video" : "audio");
      const url = URL.createObjectURL(file);
      let done = false;
      const finish = value => {
        if (done) return;
        done = true;
        clearTimeout(timer);
        media.onloadedmetadata = media.onerror = null;
        media.removeAttribute("src");
        media.load();
        URL.revokeObjectURL(url);
        resolve(value);
      };
      const timer = setTimeout(() => finish(null), 5000);
      media.onloadedmetadata = () => finish(Number.isFinite(media.duration) && media.duration > 0 ? Math.round(media.duration) : null);
      media.onerror = () => finish(null);
      media.preload = "metadata";
      media.src = url;
    });
  }

  async function responseError(response, fallback) {
    try { return (await response.json()).error || fallback; }
    catch (_) { return fallback; }
  }

  function contentType(file) {
    const aliases = {"audio/x-m4a": "audio/mp4", "audio/mp3": "audio/mpeg", "audio/x-wav": "audio/wav", "video/x-m4v": "video/mp4"};
    if (aliases[file.type]) return aliases[file.type];
    if (file.type && file.type !== "application/octet-stream") return file.type;
    return ({jpg: "image/jpeg", jpeg: "image/jpeg", png: "image/png", gif: "image/gif", webp: "image/webp", avif: "image/avif",
      mp4: "video/mp4", m4v: "video/mp4", webm: "video/webm", mov: "video/quicktime", mp3: "audio/mpeg", m4a: "audio/mp4",
      ogg: "audio/ogg", oga: "audio/ogg", wav: "audio/wav", pdf: "application/pdf", zip: "application/zip", txt: "text/plain", md: "text/plain"
    })[file.name.toLowerCase().split(".").pop()] || "application/octet-stream";
  }
})();
