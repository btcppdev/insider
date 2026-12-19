(() => {
  const overflow = document.querySelector('[data-editor-more]');
  if (overflow) {
    document.addEventListener('click', event => {if (!overflow.contains(event.target) || event.target.closest('a,button')) overflow.open = false;});
    overflow.addEventListener('change', () => {overflow.open = false;});
    overflow.addEventListener('keydown', event => {if (event.key === 'Escape') {event.preventDefault();overflow.open = false;overflow.querySelector('summary').focus();}});
  }
  if (document.querySelector('[data-review-workspace]')) return;
  const form = document.getElementById('publication-editor');
  const modeInputs = [...document.querySelectorAll('[data-edit-mode]')];
  const mode = () => modeInputs.find(input => input.checked || input.type === 'hidden')?.value;
  const syncMode = () => {
    if (!modeInputs.length) return;
    const suggesting = mode() === 'suggest';
    document.querySelector('[data-suggestion-note]')?.toggleAttribute('hidden', !suggesting);
    document.querySelectorAll('[form="publication-editor"][name="action"][value="draft"]').forEach(button => {
      button.dataset.editLabel ||= button.textContent;
      button.textContent = suggesting ? 'Submit suggestion' : button.dataset.editLabel;
    });
    document.querySelectorAll('[form="publication-editor"][name="action"][value="schedule"], [form="publication-editor"][name="action"][value="review"]').forEach(button => { button.disabled = suggesting; });
  };
  if (new URLSearchParams(location.search).get('mode') === 'suggest') {
    const suggest = modeInputs.find(input => input.type === 'radio' && input.value === 'suggest');
    if (suggest) suggest.checked = true;
  }
  modeInputs.forEach(input => input.addEventListener('change', syncMode));
  syncMode();
  const shell = form?.closest('.editor-shell');
  if (shell && window.ResizeObserver) {
    const topbar = shell.querySelector('.editor-topbar');
    const tools = shell.querySelector('.editor-review-tools');
    const sizeToolbar = () => {
      shell.style.setProperty('--editor-topbar-height', `${topbar?.getBoundingClientRect().height || 0}px`);
      shell.style.setProperty('--review-tools-height', `${tools?.getBoundingClientRect().height || 0}px`);
    };
    const observer = new ResizeObserver(sizeToolbar);
    if (topbar) observer.observe(topbar);
    if (tools) observer.observe(tools);
    sizeToolbar();
  }

  const responseError = async response => {
    if (response.headers.get('Content-Type')?.includes('text/html')) return new Error('Could not save. Your text is still here. Check your sign-in in another tab, then try again.');
    return new Error((await response.text()).trim() || 'Could not save. Your text is still here. Try again.');
  };
  form?.addEventListener('submit', async event => {
    if (mode() !== 'suggest' || event.submitter?.getAttribute('formaction')) return;
    event.preventDefault();
    const button = event.submitter;
    const values = new URLSearchParams(new FormData(form));
    if (button?.name) values.set(button.name, button.value);
    if (button) button.disabled = true;
    try {
      const response = await fetch(form.getAttribute('action'), {method: 'POST', body: values});
      if (!response.ok) throw await responseError(response);
      if (!new URL(response.url).pathname.endsWith('/reviews')) throw new Error('Sign in again in another tab, then resubmit. Your edits are still here.');
      window.location.assign(response.url);
    } catch (error) {
      let message = document.querySelector('[data-suggestion-error]');
      if (!message) { message = document.createElement('p'); message.className = 'review-message'; message.dataset.suggestionError = ''; message.setAttribute('role', 'alert'); form.prepend(message); }
      message.textContent = error.message || 'Your suggestion could not be saved.';
      message.scrollIntoView({block: 'nearest'});
      if (button) button.disabled = false;
    }
  });

  const dialog = document.querySelector('[data-changes-dialog]');
  document.querySelector('[data-close-changes]')?.addEventListener('click', () => dialog.close());
  const renderDiff = (container, fields) => {
    container.replaceChildren();
    if (!fields.length) { container.textContent = 'No writing changes since the last save.'; return; }
    for (const field of fields) {
      const section = document.createElement('section'); section.className = 'review-diff';
      const heading = document.createElement('h3'); heading.textContent = field.label; section.append(heading);
      for (const line of field.lines) {
        const row = document.createElement('div'); row.className = `diff-line diff-line--${line.kind}`;
        for (const [className, value] of [['diff-number', line.old || ''], ['diff-number', line.new || ''], ['diff-sign', line.kind === 'added' ? '+' : line.kind === 'removed' ? '−' : ''], ['diff-text', line.text]]) {
          const cell = document.createElement('span'); cell.className = className; cell.textContent = value; row.append(cell);
        }
        section.append(row);
      }
      container.append(section);
    }
  };
  document.querySelector('[data-unsaved-diff]')?.addEventListener('click', async () => {
    if (!form || !dialog) return;
    const body = dialog.querySelector('[data-changes-body]');
    body.textContent = 'Comparing your writing…'; dialog.showModal();
    try {
      const response = await fetch(`/studio/articles/${encodeURIComponent(form.dataset.publicationId)}/changes`, {
        method: 'POST', redirect: 'error', headers: {'Content-Type': 'application/json', 'X-CSRF-Token': form.elements.csrf.value},
        body: JSON.stringify({version: form.elements.version.value, content: {title: form.elements.title.value, subtitle: form.elements.dek.value, markdown: form.elements.markdown.value}})
      });
      if (!response.ok) throw await responseError(response);
      renderDiff(body, await response.json());
    } catch (error) { body.textContent = error.message || 'Unable to compare changes.'; }
  });
  document.querySelector('[data-show-context]')?.addEventListener('change', event => {
    document.querySelector('[data-review-diffs]').classList.toggle('show-context', event.target.checked);
  });
  if (location.hash === '#history') document.querySelector('#history')?.setAttribute('open', '');

  let selectedPassage = null;
  const writingFields = form ? [form.elements.title, form.elements.dek, form.elements.markdown].filter(Boolean) : [];
  const rememberSelection = field => {
    const text = field.value.slice(field.selectionStart, field.selectionEnd);
    selectedPassage = text.trim() ? {text, field: field.name === 'dek' ? 'subtitle' : field.name} : null;
  };
  writingFields.forEach(field => {
    field.addEventListener('select', () => rememberSelection(field));
    field.addEventListener('keyup', () => rememberSelection(field));
    field.addEventListener('pointerup', () => rememberSelection(field));
    field.addEventListener('input', () => { selectedPassage = null; });
  });
  const setQuote = (comment, passage) => {
    comment.elements.quote.value = passage?.text || '';
    comment.elements.field.value = passage?.field || '';
    comment.querySelector('[data-comment-quote]').textContent = passage?.text || '';
    comment.querySelector('[data-comment-anchor]').hidden = !passage;
  };
  const focusComment = passage => {
    const comment = document.querySelector('[data-new-comment]');
    if (!comment) return;
    if (passage && new TextEncoder().encode(passage.text).length > 4000) {
      const error = document.querySelector('[data-comment-error]');
      error.textContent = 'Choose a shorter passage to attach to your comment.';
      error.hidden = false;
    } else if (passage) setQuote(comment, passage);
    comment.closest('[data-comment-panel]').scrollIntoView({block: 'start', behavior: 'instant'});
    comment.elements.body.focus({preventScroll: true});
  };
  document.addEventListener('click', event => {
    if (event.target.closest('[data-focus-comment]')) focusComment(selectedPassage);
    const passageButton = event.target.closest('[data-comment-passage]');
    if (passageButton) focusComment({text: passageButton.closest('.diff-line').querySelector('.diff-text').textContent, field: passageButton.closest('[data-diff-field]').dataset.diffField});
    if (event.target.closest('[data-clear-quote]')) {
      selectedPassage = null;
      const comment = document.querySelector('[data-new-comment]');
      setQuote(comment, null);
      comment.elements.body.focus();
    }
  });
  document.addEventListener('keydown', event => {
    if (!(event.metaKey || event.ctrlKey)) return;
    if (event.altKey && (event.code === 'KeyM' || event.key.toLowerCase() === 'm') && writingFields.includes(event.target)) {
      event.preventDefault(); rememberSelection(event.target); focusComment(selectedPassage);
    } else if (event.key === 'Enter' && event.target.matches('[data-review-inline] textarea')) {
      event.preventDefault();
      event.target.form.requestSubmit();
    }
  });

  let savingComment = false;
  document.addEventListener('submit', async event => {
    const reviewForm = event.target.closest('[data-review-form]');
    if (!reviewForm) return;
    event.preventDefault();
    const inline = reviewForm.hasAttribute('data-review-inline');
    const panel = reviewForm.closest('[data-comment-panel]');
    if (inline && savingComment) return;
    const message = inline ? panel.querySelector('[data-comment-error]') : document.querySelector('[data-review-error]');
    if (message) message.hidden = true;
    if (inline) panel.querySelector('[data-comment-status]').textContent = '';
    const values = new URLSearchParams(new FormData(reviewForm));
    if (event.submitter?.name) values.set(event.submitter.name, event.submitter.value);
    const buttons = [...reviewForm.querySelectorAll('button')];
    buttons.forEach(button => { button.disabled = true; });
    reviewForm.setAttribute('aria-busy', 'true');
    if (inline) savingComment = true;
    try {
      const response = await fetch(reviewForm.getAttribute('action'), {method: 'POST', body: values});
      if (!response.ok) throw await responseError(response);
      if (!new URL(response.url).pathname.endsWith('/reviews')) throw new Error('Check your sign-in in another tab, then try again. Your text is still here.');
      if (!inline) { window.location.assign(response.url); return; }
      const documentCopy = new DOMParser().parseFromString(await response.text(), 'text/html');
      const next = documentCopy.querySelector('[data-comment-panel]');
      if (!next) throw new Error('Check your sign-in in another tab, then try again. Your text is still here.');
      // Preserve text being composed in other threads while this request was running.
      const drafts = new Map([...panel.querySelectorAll('[data-comment-key]')]
        .filter(item => item !== reviewForm)
        .map(item => [item.dataset.commentKey, Object.fromEntries([...new FormData(item)].filter(([name]) => ['body', 'quote', 'field'].includes(name)))]));
      const resolvedOpen = panel.querySelector('.resolved-comments')?.open;
      const scrollTop = panel.parentElement.scrollTop;
      panel.replaceChildren(...next.childNodes);
      for (const item of panel.querySelectorAll('[data-comment-key]')) {
        const draft = drafts.get(item.dataset.commentKey);
        if (!draft) continue;
        for (const [key, value] of Object.entries(draft)) if (item.elements[key]) item.elements[key].value = value;
        if (draft.quote) setQuote(item, {text: draft.quote, field: draft.field});
      }
      const resolved = panel.querySelector('.resolved-comments');
      if (resolved) resolved.open = Boolean(resolvedOpen);
      panel.parentElement.scrollTop = scrollTop;
      const count = panel.querySelector('[data-comment-count]').textContent;
      document.querySelectorAll('[data-comment-total]').forEach(total => { total.textContent = count; });
      const status = panel.querySelector('[data-comment-status]');
      status.textContent = values.get('action') === 'resolve' ? 'Resolved.' : values.get('action') === 'reopen' ? 'Reopened.' : values.get('thread_id') ? 'Reply added.' : 'Comment added.';
      if (values.get('action') === 'comment') {
        const key = reviewForm.dataset.commentKey;
        const target = [...panel.querySelectorAll('[data-comment-key]')].find(item => item.dataset.commentKey === key);
        target?.elements.body.focus({preventScroll: true});
      } else {
        const target = panel.querySelector('.comment-panel-heading button');
        target?.focus({preventScroll: true});
      }
      selectedPassage = null;
    } catch (error) {
      if (message) { message.hidden = false; message.textContent = error.message || 'Could not save. Your text is still here.'; }
      buttons.forEach(button => { button.disabled = false; });
    } finally {
      reviewForm.removeAttribute('aria-busy');
      if (inline) savingComment = false;
    }
  });
})();
