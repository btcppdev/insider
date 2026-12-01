(() => {
  const form = document.getElementById('publication-editor');
  const mode = document.querySelector('[data-edit-mode]');
  const syncMode = () => {
    const suggesting = mode?.value === 'suggest';
    document.querySelector('[data-review-mode-help]')?.toggleAttribute('hidden', !suggesting);
    document.querySelector('[data-suggestion-note]')?.toggleAttribute('hidden', !suggesting);
    document.querySelectorAll('[form="publication-editor"][name="action"][value="draft"]').forEach(button => { button.textContent = suggesting ? 'Submit suggestion' : 'Save draft'; });
    document.querySelectorAll('[form="publication-editor"][name="action"][value="schedule"]').forEach(button => { button.disabled = suggesting; });
  };
  if (mode) { mode.addEventListener('change', syncMode); syncMode(); }
  form?.addEventListener('submit', async event => {
    if (mode?.value !== 'suggest' || event.submitter?.getAttribute('formaction')) return;
    event.preventDefault();
    const button = event.submitter;
    const values = new URLSearchParams(new FormData(form));
    if (button?.name) values.set(button.name, button.value);
    if (button) button.disabled = true;
    try {
      const response = await fetch(form.getAttribute('action'), {method:'POST', body:values});
      if (!response.ok) throw new Error(await response.text());
      window.location.assign(response.url);
    } catch(error) {
      let message = document.querySelector('[data-suggestion-error]');
      if (!message) { message = document.createElement('p'); message.className = 'review-message'; message.dataset.suggestionError = ''; message.setAttribute('role','alert'); form.prepend(message); }
      message.textContent = error.message || 'Your suggestion could not be saved. Your writing is still here.';
      message.scrollIntoView({block:'nearest'});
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
        method:'POST', redirect:'error', headers:{'Content-Type':'application/json','X-CSRF-Token':form.elements.csrf.value},
        body:JSON.stringify({version:form.elements.version.value,content:{title:form.elements.title.value,subtitle:form.elements.dek.value,markdown:form.elements.markdown.value}})
      });
      if (!response.ok) throw new Error(await response.text());
      renderDiff(body, await response.json());
    } catch(error) { body.textContent = error.message || 'Unable to compare changes. Your writing is still in the editor.'; }
  });
  document.querySelector('[data-show-context]')?.addEventListener('change', event => {
    document.querySelector('[data-review-diffs]').classList.toggle('show-context', event.target.checked);
  });
  document.querySelectorAll('[data-comment-passage]').forEach(button => {
    button.addEventListener('click', () => {
      const comment = document.querySelector('[data-new-comment]');
      if (!comment) return;
      comment.elements.quote.value = button.closest('.diff-line').querySelector('.diff-text').textContent;
      comment.elements.field.value = button.closest('[data-diff-field]').dataset.diffField;
      comment.querySelector('details').open = true;
      comment.scrollIntoView({block:'center',behavior:'smooth'});
      comment.elements.body.focus({preventScroll:true});
    });
  });
  document.querySelectorAll('[data-review-form]').forEach(reviewForm => {
    reviewForm.addEventListener('submit', async event => {
      event.preventDefault();
      const message = document.querySelector('[data-review-error]');
      const values = new URLSearchParams(new FormData(reviewForm));
      if (event.submitter?.name) values.set(event.submitter.name, event.submitter.value);
      const buttons = [...reviewForm.querySelectorAll('button')]; buttons.forEach(button => {button.disabled = true;});
      try {
        const response = await fetch(reviewForm.getAttribute('action'), {method:'POST', body:values});
        if (!response.ok) throw new Error(await response.text());
        window.location.assign(response.url);
      } catch(error) {
        message.hidden = false; message.textContent = error.message || 'Your change could not be saved. Your writing is still here.';
        message.scrollIntoView({block:'nearest'}); buttons.forEach(button => {button.disabled = false;});
      }
    });
  });
})();
