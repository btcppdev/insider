(() => {
  const grid = document.querySelector('.calendar-grid:not(.calendar-grid--agenda)');
  if (!grid) return;
  const content = grid.closest('.studio-content');
  const days = [...grid.querySelectorAll('.calendar-day')];
  const month = grid.classList.contains('calendar-grid--month');
  grid.style.setProperty('--calendar-weeks', days.length / 7);
  let frame;

  function fit() {
    frame = undefined;
    const desktop = content.clientWidth > 760;
    if (desktop) {
      const top = grid.getBoundingClientRect().top + window.scrollY;
      grid.style.setProperty('--calendar-grid-height', `${Math.max(260, window.innerHeight - top - 20)}px`);
    } else {
      grid.style.removeProperty('--calendar-grid-height');
    }
    grid.classList.toggle('calendar-grid--dense', desktop && month && days[0].clientHeight < 74);
    for (const day of days) {
      const list = day.querySelector('.calendar-day-events');
      if (!month) {
        if (desktop && list.scrollHeight > list.clientHeight) list.tabIndex = 0;
        else list.removeAttribute('tabindex');
        continue;
      }
      const cards = [...list.querySelectorAll('.calendar-event')];
      cards.forEach(card => { card.hidden = false; });
      let visible = cards.length;
      if (desktop) {
        const gap = parseFloat(getComputedStyle(list).rowGap) || 0;
        let used = 0;
        visible = 0;
        for (const card of cards) {
          const height = card.getBoundingClientRect().height;
          if (used + height <= list.clientHeight + 1) {
            used += height + gap;
            visible++;
          } else {
            card.hidden = true;
          }
        }
      }
      const more = day.querySelector('.calendar-more');
      if (more) {
        const remaining = Number(day.dataset.calendarCount) - visible;
        more.hidden = remaining === 0;
        more.querySelector('[data-calendar-more]').textContent = visible ? `+ ${remaining} more` : `${remaining} ${remaining === 1 ? 'entry' : 'entries'}`;
      }
    }
  }
  function queueFit() {
    if (frame === undefined) frame = requestAnimationFrame(fit);
  }
  window.addEventListener('resize', queueFit);
  const observer = new ResizeObserver(queueFit);
  document.querySelectorAll('.studio-page-heading, .calendar-toolbar, .calendar-tools').forEach(el => observer.observe(el));
  document.fonts.ready.then(queueFit);
  queueFit();
})();

(() => {
  const dialog = document.querySelector('#calendar-editor');
  if (!dialog || typeof dialog.showModal !== 'function') return;
  const find = (name) => dialog.querySelector(`[data-calendar-${name}]`);
  const form = find('form');
  const field = (name) => form.elements.namedItem(name);
  const title = dialog.querySelector('#calendar-editor-title');
  let current, endpoint, channel, request, opener, saving = false;

  function showError(message) {
    find('error').textContent = message;
    find('error').hidden = false;
    find('reload').hidden = false;
    find('error').focus();
  }

  async function readResponse(response) {
    if (response.redirected) throw new Error('Your session may have expired. Reload the calendar to sign in again.');
    const type = response.headers.get('content-type') || '';
    if (!type.includes('application/json')) throw new Error('Unable to load this schedule. Reload the calendar and try again.');
    const result = await response.json();
    if (!response.ok) {
      const error = new Error(result.error?.message || 'Unable to update this schedule.');
      error.code = result.error?.code;
      throw error;
    }
    return result.data;
  }

  function refreshOptions() {
    if (!current || current.mode !== 'publication') return;
    const email = find('destinations').querySelector('input[value="email"]');
    find('email-time').hidden = !email?.checked;
    field('email_send_at').disabled = !current.can_edit || !email?.checked;
    const nostr = find('destinations').querySelector('input[value="nostr"]');
    const approval = current.can_edit && nostr?.checked && (!current.nostr_approved || field('publish_at').value !== current.publish_at);
    find('nostr-note').hidden = !approval;
    find('save').value = approval ? 'prepare_nostr' : 'reschedule';
    find('save').textContent = approval ? 'Save for Nostr approval' : 'Save schedule';
  }

  function render(data) {
    current = data;
    title.textContent = data.title;
    find('subtitle').textContent = `${data.kind} · ${data.status.replaceAll('_', ' ')} · ${channel}`;
    field('version').value = data.version;
    field('return_to').value = window.location.pathname + window.location.search;
    dialog.querySelectorAll('[data-calendar-timezone]').forEach(el => { el.textContent = data.timezone; });
    find('reason').textContent = data.reason;
    find('reason').hidden = !data.reason;
    find('full-editor').href = data.editor_url;
    find('full-editor').textContent = data.mode === 'digest' ? 'Open digest settings →' : 'Open full editor →';
    find('save').hidden = !data.can_edit;
    find('unschedule').hidden = !data.can_edit || data.mode !== 'publication';
    find('unschedule-hint').hidden = find('unschedule').hidden;
    find('publication').hidden = data.mode !== 'publication';
    find('post-fields').disabled = data.mode !== 'publication' || !data.can_edit;
    find('post-fields').hidden = !data.can_edit;
    find('publication').classList.toggle('calendar-editor-columns--read-only', !data.can_edit);
    find('digest-fields').hidden = data.mode !== 'digest';
    find('digest-fields').disabled = data.mode !== 'digest' || !data.can_edit;
    find('nostr-note').hidden = true;
    if (data.mode === 'digest') {
      field('weekday').value = String(data.weekday);
      field('time').value = data.time;
      field('enabled').checked = data.enabled;
      find('save').textContent = 'Save weekly schedule';
      find('save').value = 'save';
    } else {
      field('publish_at').value = data.publish_at;
      field('email_send_at').value = data.email_send_at;
      find('destinations').replaceChildren();
      for (const destination of data.destinations) {
        const label = document.createElement('label');
        label.className = 'calendar-destination-option';
        const checkbox = document.createElement('input');
        checkbox.type = 'checkbox';
        checkbox.name = 'destinations';
        checkbox.value = destination.value;
        checkbox.checked = destination.selected;
        checkbox.disabled = destination.locked;
        const copy = document.createElement('span');
        const name = document.createElement('strong');
        name.textContent = destination.label;
        copy.append(name);
        if (destination.note) {
          const note = document.createElement('small');
          note.textContent = destination.note;
          copy.append(note);
        }
        label.append(checkbox, copy);
        find('destinations').append(label);
      }
      find('deliveries').replaceChildren();
      for (const delivery of data.deliveries) {
        const item = document.createElement('li');
        const label = document.createElement('strong');
        label.textContent = delivery.Label;
        const time = document.createElement('span');
        time.textContent = delivery.Time;
        const status = document.createElement('span');
        status.textContent = delivery.Status;
        item.append(label, time, status);
        if (delivery.Note) {
          const note = document.createElement('small');
          note.textContent = delivery.Note;
          item.append(note);
        }
        find('deliveries').append(item);
      }
      refreshOptions();
    }
    find('content').hidden = false;
    dialog.removeAttribute('aria-busy');
    title.focus();
  }

  async function load() {
    request?.abort();
    const active = new AbortController();
    request = active;
    current = null;
    title.textContent = 'Loading schedule…';
    find('subtitle').textContent = channel;
    find('content').hidden = true;
    find('error').hidden = true;
    find('reload').hidden = true;
    dialog.setAttribute('aria-busy', 'true');
    try {
      const response = await fetch(endpoint, {headers: {Accept: 'application/json'}, signal: active.signal});
      const data = await readResponse(response);
      if (active.signal.aborted || !dialog.open) return;
      render(data);
    } catch (error) {
      if (active.signal.aborted) return;
      title.textContent = 'Schedule unavailable';
      dialog.removeAttribute('aria-busy');
      showError(error.message);
    }
  }

  document.addEventListener('click', event => {
    const link = event.target.closest('a[data-calendar-edit]');
    if (!link?.dataset.calendarEdit || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    opener = link;
    endpoint = link.dataset.calendarEdit;
    channel = link.dataset.calendarChannel;
    form.action = endpoint;
    dialog.showModal();
    document.documentElement.classList.add('calendar-editor-open');
    load();
  });
  dialog.querySelectorAll('[data-calendar-close]').forEach(button => button.addEventListener('click', () => { if (!saving) dialog.close(); }));
  dialog.addEventListener('cancel', event => { if (saving) event.preventDefault(); });
  dialog.addEventListener('click', event => {
    if (event.target !== dialog || saving) return;
    const bounds = dialog.getBoundingClientRect();
    if (event.clientX < bounds.left || event.clientX > bounds.right || event.clientY < bounds.top || event.clientY > bounds.bottom) dialog.close();
  });
  dialog.addEventListener('close', () => {
    request?.abort();
    document.documentElement.classList.remove('calendar-editor-open');
    opener?.focus({preventScroll: true});
  });
  find('reload').addEventListener('click', () => { if (!saving) load(); });
  form.addEventListener('input', refreshOptions);
  form.addEventListener('change', refreshOptions);
  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (saving || !current?.can_edit) return;
    const body = new URLSearchParams(new FormData(form));
    body.set('action', event.submitter?.value || find('save').value);
    saving = true;
    find('save').disabled = true;
    find('unschedule').disabled = true;
    find('reload').disabled = true;
    find('error').hidden = true;
    form.setAttribute('aria-busy', 'true');
    try {
      const response = await fetch(endpoint, {method: 'POST', headers: {Accept: 'application/json'}, body});
      const result = await readResponse(response);
      window.location.assign(result.redirect);
    } catch (error) {
      if (error.code === 'nostr_approval_required') {
        current.nostr_approved = false;
        refreshOptions();
      }
      showError(error.message);
    } finally {
      saving = false;
      find('save').disabled = false;
      find('unschedule').disabled = false;
      find('reload').disabled = false;
      form.removeAttribute('aria-busy');
    }
  });
})();
