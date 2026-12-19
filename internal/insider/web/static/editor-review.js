(() => {
  const shell = document.querySelector('[data-review-workspace]');
  if (!shell) return;
  const form = document.getElementById('publication-editor');
  const fields = {title: form.elements.title, subtitle: form.elements.dek, markdown: form.elements.markdown};
  const endpoint = `${form.getAttribute('action')}/reviews`;
  const message = shell.querySelector('[data-workspace-message]');
  const modeInputs = [...shell.querySelectorAll('[data-edit-mode]')];
  const selectionTools = shell.querySelector('[data-selection-tools]');
  const passageForm = shell.querySelector('[data-passage-form]');
  const editingBanner = shell.querySelector('[data-suggestion-editing]');
  const writingViewButton = shell.querySelector('[data-writing-view]');
  let reviewVisible = false;
  let diffLayout = 'inline', discussionOpen = false;
  let state = JSON.parse(shell.querySelector('[data-review-state]').textContent);
  let active = null, activeVersion = '', activeBaseline = null, activeNote = '', selection = null, passage = null, busy = false;
  let baseline = state.content;
  const content = () => Object.fromEntries(Object.entries(fields).map(([name, field]) => [name, field.value.replace(/\r\n/g, '\n')]));
  const equal = (a, b) => ['title', 'subtitle', 'markdown'].every(key => a[key] === b[key]);
  const currentMode = () => active ? 'suggest' : modeInputs.find(input => input.checked || input.type === 'hidden' || input.tagName === 'SELECT')?.value;
  const formSnapshot = () => JSON.stringify([...new FormData(form)].filter(([name]) => !['csrf', 'version', 'edit_mode', 'review_note', 'review_workspace'].includes(name)));
  let settingsBaseline = formSnapshot();
  const dirty = () => !equal(content(), active ? activeBaseline : baseline) || (active ? form.elements.review_note.value !== activeNote : settingsBaseline !== formSnapshot());
  const unsentComments = () => [...shell.querySelectorAll('[data-comment-key] textarea[name="body"]')].some(input => input.value.trim());
  const tell = (text, error = false) => {
    message.textContent = text; message.hidden = !text;
    message.classList.toggle('sr-only', !error);
    message.classList.toggle('workspace-message', error);
    message.classList.toggle('workspace-message--error', error);
    message.setAttribute('role', error ? 'alert' : 'status');
  };
  const setWriting = value => {
    shell.querySelector('[data-composer-write]')?.click();
    for (const [name, field] of Object.entries(fields)) {
      field.value = value[name];
      field.dispatchEvent(new Event('input', {bubbles: true}));
    }
  };
  const itemFor = id => state.suggestions.find(item => item.suggestion.id === id);
  const syncMode = () => {
    const suggesting = currentMode() === 'suggest';
    shell.querySelector('[data-suggestion-note]')?.toggleAttribute('hidden', !suggesting || reviewVisible);
    shell.querySelectorAll('[form="publication-editor"][name="action"][value="draft"]').forEach(button => {
      button.dataset.editLabel ||= button.textContent;
      button.textContent = active ? 'Update suggestion' : suggesting ? 'Submit suggestion' : button.dataset.editLabel;
      button.hidden = reviewVisible;
    });
    shell.querySelectorAll('[form="publication-editor"][name="action"][value="schedule"], [form="publication-editor"][name="action"][value="review"]').forEach(button => { button.disabled = suggesting; });
    modeInputs.forEach(input => { if (input.type !== 'hidden') input.disabled = Boolean(active); });
    shell.querySelector('[data-open-settings]')?.toggleAttribute('hidden', Boolean(active));
    editingBanner.hidden = !active;
    shell.querySelectorAll('[data-suggestion-id]').forEach(card => card.classList.toggle('document-suggestion--active', card.dataset.suggestionId === active?.suggestion.id));
  };
  const restoreDraft = () => {
    active = null; activeBaseline = null; activeVersion = '';
    setWriting(state.content); baseline = state.content; form.elements.version.value = state.version;
    form.elements.review_note.value = ''; settingsBaseline = formSnapshot(); syncMode();
  };
  const ensureClean = () => {
    if (!dirty()) return true;
    tell(active ? 'Update your suggestion before switching, so your changes are kept.' : 'Save your draft changes before reviewing another change. Your writing is still here.', true);
    return false;
  };
  const syncDiffLayout = () => {
    shell.querySelector('[data-review-document]').dataset.diffLayout = diffLayout;
    shell.querySelectorAll('button[data-diff-layout]').forEach(button => button.setAttribute('aria-pressed',String(reviewVisible && button.dataset.diffLayout === diffLayout)));
    shell.classList.toggle('review-discussion-open',discussionOpen);
    shell.querySelector('[data-toggle-discussion]')?.setAttribute('aria-expanded',String(discussionOpen));
  };
  const setReviewView = (review, checkWriting = true) => {
    if (review && checkWriting && !ensureClean()) return false;
    if (review && active) restoreDraft();
    reviewVisible = review;
    shell.classList.toggle('is-reviewing',review);
    form.hidden = review;
    shell.querySelector('[data-review-document]').hidden = !review;
    shell.querySelector('.editor-writing-fields').hidden = review;
    writingViewButton.setAttribute('aria-pressed', String(!review));
    shell.querySelector('.review-mode-switch')?.toggleAttribute('hidden', review);
    shell.querySelector('.suggesting-indicator')?.toggleAttribute('hidden', review);
    if (!review) for (const field of [fields.title, fields.subtitle]) {
      field.style.height = 'auto';field.style.height = `${field.scrollHeight}px`;
    }
    selectionTools.hidden = review || !selection;
    syncMode();
    syncDiffLayout();
    tell('');
    return true;
  };
  const changeFor = number => state.suggestions.flatMap(item => item.changes || []).find(change => change.number === Number(number));
  const selectReviewChange = (number, fromDocument = false) => {
    const change = changeFor(number); if (!change) return;
    if (!setReviewView(true)) return;
    shell.querySelectorAll('[data-suggestion-id]').forEach(card => card.classList.toggle('document-suggestion--selected', card.dataset.suggestionId === change.suggestion_id));
    shell.querySelectorAll('[data-card-change]').forEach(card => card.classList.toggle('suggestion-word-change--selected', Number(card.dataset.cardChange) === change.number));
    const hunk = change.anchored ? shell.querySelector(`[data-review-changes~="${change.number}"]`) : shell.querySelector(`[data-hunk-proposal="${change.suggestion_id}"]`);
    shell.querySelectorAll('[data-review-hunk]').forEach(block => block.classList.toggle('document-diff-hunk--selected',block === hunk));
    hunk?.scrollIntoView({block:'center',behavior:'instant'});hunk?.focus({preventScroll:true});
    tell(change.anchored ? '' : 'This comparison shows the earlier draft. Revise this suggestion against the current wording before accepting.',!change.anchored);
  };
  const locate = (fieldName, quote) => {
    const field = fields[fieldName];
    if (!field || !quote) return false;
    const start = field.value.indexOf(quote);
    if (start < 0 || field.value.indexOf(quote, start + 1) >= 0) return false;
    setReviewView(false);
    if (fieldName === 'markdown') shell.querySelector('[data-composer-write]')?.click();
    field.focus({preventScroll: true}); field.setSelectionRange(start, start + quote.length);
    // Native selection keeps Markdown editing intact, including keyboard use.
    field.blur(); field.focus({preventScroll: true});
    field.scrollIntoView({block: 'center', behavior: 'instant'});
    return true;
  };
  const locateSuggestion = id => {
    const item = itemFor(id); if (!item) return;
    if (item.changes?.length) selectReviewChange(item.changes[0].number);
    else tell('This wording is already in the current draft.');
  };
  const beginEditing = id => {
    const item = itemFor(id);
    if (!item?.own || !state.can_suggest || busy || !ensureClean()) return;
    setReviewView(false);
    active = item; activeVersion = state.version; activeBaseline = item.working;
    setWriting(item.working); activeNote = item.suggestion.note || ''; form.elements.review_note.value = activeNote;
    const note = shell.querySelector('[data-suggestion-note]'); if (note) note.open = Boolean(item.suggestion.note);
    shell.querySelector('[data-suggestion-editing-description]').textContent = item.conflict
      ? 'This passage changed. The editor shows the current draft; use your previous proposal in the margin to revise it.'
      : 'Edit the Markdown here. Updating changes your proposal, not the approved draft.';
    syncMode(); tell('');
    editingBanner.scrollIntoView({block: 'center', behavior: 'instant'});
  };
  const captureCommentDrafts = except => new Map([...shell.querySelectorAll('[data-comment-key]')].filter(el => el !== except).map(el => [el.dataset.commentKey, Object.fromEntries([...new FormData(el)].filter(([key]) => ['body', 'quote', 'field', 'suggestion_id'].includes(key)))]));
  const setQuote = (comment, quote) => {
    comment.elements.quote.value = quote?.text || ''; comment.elements.field.value = quote?.field || '';
    comment.querySelector('[data-comment-quote]').textContent = quote?.text || '';
    comment.querySelector('[data-comment-anchor]').hidden = !quote;
  };
  const focusComment = (quote, suggestionID = '') => {
    const comment = shell.querySelector('[data-new-comment]'); if (!comment) return;
    discussionOpen = true;syncDiffLayout();
    if (quote && new TextEncoder().encode(quote.text).length > 4000) { tell('Select a shorter passage for this comment.', true); return; }
    let input = comment.elements.suggestion_id;
    if (!input) { input = document.createElement('input'); input.type = 'hidden'; input.name = 'suggestion_id'; comment.append(input); }
    input.value = suggestionID || active?.suggestion.id || '';
    setQuote(comment, quote);
    comment.closest('[data-comment-compose]').open = true;
    comment.scrollIntoView({block: 'center', behavior: 'instant'}); comment.elements.body.focus({preventScroll: true});
  };
  const responseError = async response => {
    const html = response.headers.get('Content-Type')?.includes('text/html');
    return new Error(html ? 'Sign in again in another tab, then retry. Your writing is still here.' : (await response.text()).trim() || 'Could not save. Your writing is still here.');
  };
  async function send(values, submittedForm, action, savedContent) {
    if (busy) return null;
    const changesDraft = action === 'accept' || action === 'restore';
    if (changesDraft && (active || !ensureClean())) { if (active) tell('Return to the draft before accepting a suggestion.', true); return null; }
    if (['accept','reject','withdraw'].includes(action) && [...shell.querySelectorAll('[data-hunk-proposal]')].some(hunk => hunk.dataset.hunkProposal === values.get('review_id') && hunk.querySelector('[data-inline-comment] textarea')?.value.trim())) {
      tell('Post or clear your unfinished reply before closing this suggestion.',true);return null;
    }
    busy = true; tell('Saving…');
    values.set('csrf', form.elements.csrf.value); values.set('review_workspace', 'editor');
    const buttons = [...(submittedForm || shell).querySelectorAll('button[type="submit"], button[name="action"]')];
    const previousDisabled = buttons.map(button => button.disabled); buttons.forEach(button => { button.disabled = true; });
    const writing = shell.querySelector('.editor-writing-fields');
    const wasDisabled = writing.disabled;
    const freezeWriting = changesDraft || Boolean(savedContent);
    if (freezeWriting) writing.disabled = true;
    const frozenInputs = savedContent ? [form.elements.review_note] : [...(submittedForm?.querySelectorAll('textarea, input:not([type="hidden"])') || [])];
    const inputDisabled = frozenInputs.map(input => input.disabled);
    frozenInputs.forEach(input => {input.disabled = true;});
    try {
      const response = await fetch(endpoint, {method: 'POST', body: values});
      if (!response.ok) throw await responseError(response);
      if (!new URL(response.url).pathname.endsWith('/edit')) throw new Error('Sign in again in another tab, then retry. Your writing is still here.');
      const next = new DOMParser().parseFromString(await response.text(), 'text/html');
      const nextPanel = next.querySelector('[data-editor-review]');
      if (!nextPanel) throw new Error('Could not refresh the review. Your writing is still here.');
      const nextState = JSON.parse(nextPanel.querySelector('[data-review-state]').textContent);
      const originalVersion = state.version;
      if (freezeWriting) writing.disabled = wasDisabled;
      frozenInputs.forEach((input, index) => {input.disabled = inputDisabled[index];});
      const previousDirty = freezeWriting ? false : dirty();
      state = nextState;
      // Capture immediately before replacement: another reply may have been
      // typed while this request was in flight.
      const comments = captureCommentDrafts(submittedForm);
      const inlineOpen = new Set([...shell.querySelectorAll('[data-inline-discussion][open]')].map(details => details.dataset.inlineDiscussion));
      const openComposer = shell.querySelector('[data-comment-compose]')?.open;
      const resolvedOpen = shell.querySelector('.resolved-comments')?.open;
      const panel = shell.querySelector('[data-editor-review]');
      const scrollTop = panel.scrollTop; panel.replaceChildren(...nextPanel.childNodes); panel.scrollTop = scrollTop;
      const nextDocument = next.querySelector('[data-review-document]');
      shell.querySelector('[data-review-document]').replaceChildren(...nextDocument.childNodes);
      shell.querySelector('[data-review-change-count]').textContent = state.change_count;
      shell.querySelector('button[data-diff-layout="inline"]').title = `${state.change_count} changes in ${state.suggestions.length} pending ${state.suggestions.length === 1 ? 'suggestion' : 'suggestions'}`;
      for (const details of shell.querySelectorAll('[data-inline-discussion]')) details.open = inlineOpen.has(details.dataset.inlineDiscussion);
      for (const el of shell.querySelectorAll('[data-comment-key]')) {
        const draft = comments.get(el.dataset.commentKey); if (!draft) continue;
        for (const [key, value] of Object.entries(draft)) {
          if (el.elements[key]) el.elements[key].value = value;
          else if (key === 'suggestion_id') { const input = document.createElement('input'); input.type='hidden'; input.name=key; input.value=value; el.append(input); }
        }
        if (draft.quote && el.hasAttribute('data-new-comment')) setQuote(el, {text:draft.quote,field:draft.field});
      }
      if (panel.querySelector('[data-comment-compose]')) panel.querySelector('[data-comment-compose]').open = Boolean(openComposer && !submittedForm?.hasAttribute('data-new-comment'));
      if (panel.querySelector('.resolved-comments')) panel.querySelector('.resolved-comments').open = Boolean(resolvedOpen);
      const count = panel.querySelector('[data-comment-count]')?.textContent || '0';
      shell.querySelectorAll('[data-comment-total]').forEach(el => {el.textContent = count;});
      let closedProposal = false;
      if (savedContent) {
        const id = new URL(response.url).searchParams.get('suggestion');
        active = itemFor(id); activeVersion = state.version; activeBaseline = content(); activeNote = form.elements.review_note.value;
        if (!active) restoreDraft();
      } else if (active && !itemFor(active.suggestion.id)) {
        if (previousDirty) closedProposal = true;
        else restoreDraft();
      } else if (!active && !previousDirty) {
        setWriting(state.content); baseline = state.content; form.elements.version.value = state.version;
        settingsBaseline = formSnapshot();
      }
      syncMode();
      syncDiffLayout();
      const approval = next.querySelector('[data-nostr-approval]');
      const oldApproval = shell.querySelector('[data-nostr-approval]');
      if (approval) { if (oldApproval) oldApproval.replaceWith(approval); else shell.querySelector('.editor-topbar').after(approval); }
      const notice = new URL(response.url).searchParams.get('notice') || 'Saved.';
      const changedElsewhere = previousDirty && originalVersion !== state.version;
      tell(closedProposal ? 'This suggestion was closed elsewhere. Your unsaved wording is still here; copy it before returning to the draft.' : changedElsewhere ? 'The draft changed elsewhere; your unsaved writing is kept.' : notice, closedProposal || changedElsewhere);
      return state;
    } catch (error) {
      tell(error.message || 'Could not save. Your writing is still here.', true);
      return null;
    } finally {
      writing.disabled = wasDisabled;
      frozenInputs.forEach((input, index) => {input.disabled = inputDisabled[index];});
      buttons.forEach((button, index) => { button.disabled = previousDisabled[index]; });
      busy = false;
    }
  }
  for (const [name, field] of Object.entries(fields)) {
    const rememberSelection = () => {
      const text = field.value.slice(field.selectionStart, field.selectionEnd);
      selection = text.trim() ? {text, field: name, start: field.selectionStart, end: field.selectionEnd} : null;
      selectionTools.hidden = !selection;
    };
    ['select', 'keyup', 'pointerup'].forEach(event => field.addEventListener(event, rememberSelection));
    field.addEventListener('input', () => {selection = null; selectionTools.hidden = true;});
  }
  const rememberReviewSelection = event => {
    if (!reviewVisible || !event.target.closest('[data-review-document]')) return;
    const range = window.getSelection();
    const parent = node => node?.nodeType === Node.ELEMENT_NODE ? node : node?.parentElement;
    if (parent(range?.anchorNode)?.closest('[data-review-hunk]') || parent(range?.focusNode)?.closest('[data-review-hunk]')) {selection=null;selectionTools.hidden=true;return;}
    const field = parent(range?.anchorNode)?.closest('[data-review-field]');
    const endField = parent(range?.focusNode)?.closest('[data-review-field]');
    const text = range?.toString() || '';
    const source = fields[field?.dataset.reviewField]?.value;
    const start = source?.indexOf(text) ?? -1;
    selection = field && field === endField && text.trim() && start >= 0 && source.indexOf(text, start + 1) < 0
      ? {field:field.dataset.reviewField,text,start,end:start + text.length} : null;
    selectionTools.hidden = !selection;
  };
  shell.addEventListener('pointerup', rememberReviewSelection);
  shell.addEventListener('keyup', rememberReviewSelection);
  modeInputs.forEach(input => input.addEventListener('change', () => {setReviewView(false);syncMode();}));
  if (new URLSearchParams(location.search).get('mode') === 'suggest') {
    const select = modeInputs.find(input => input.tagName === 'SELECT');
    if (select) select.value = 'suggest';
    else {const input = modeInputs.find(input => input.value === 'suggest' && input.type === 'radio'); if (input) input.checked = true;}
  }
  shell.addEventListener('click', event => {
    const target = event.target.closest('button, a'); if (!target) return;
    if (busy && target.matches('[data-stop-suggestion], [data-suggest-passage], [data-cancel-passage], [data-review-view], [data-writing-view], [data-show-change], [data-review-change]')) {event.preventDefault();return;}
    if (target.hasAttribute('data-review-view') && setReviewView(true)) {diffLayout=target.dataset.diffLayout;syncDiffLayout();}
    if (target.hasAttribute('data-writing-view')) setReviewView(false);
    if (target.hasAttribute('data-toggle-discussion')) {discussionOpen=!discussionOpen;syncDiffLayout();}
    if (target.hasAttribute('data-focus-reviews')) {event.preventDefault();if(setReviewView(true)) shell.querySelector('[data-review-hunk]')?.scrollIntoView({block:'center',behavior:'instant'});}
    if (target.hasAttribute('data-show-change')) selectReviewChange(target.dataset.showChange);
    if (target.hasAttribute('data-review-change')) selectReviewChange(target.dataset.reviewChange, true);
    if (target.hasAttribute('data-focus-comment')) { event.preventDefault(); focusComment(selection); }
    if (target.hasAttribute('data-clear-quote')) { setQuote(shell.querySelector('[data-new-comment]'), null); selection = null; }
    if (target.hasAttribute('data-edit-suggestion')) beginEditing(target.dataset.editSuggestion);
    if (target.hasAttribute('data-locate-suggestion')) locateSuggestion(target.dataset.locateSuggestion);
    if (target.hasAttribute('data-locate-comment') && !locate(target.dataset.field, target.dataset.quote)) tell('That passage has changed. Its original wording is kept with the comment.', true);
    if (target.hasAttribute('data-discuss-suggestion')) focusComment(null, target.dataset.discussSuggestion);
    if (target.hasAttribute('data-stop-suggestion') && (!dirty() || window.confirm('Discard your unsaved suggestion edits and return to the saved draft?'))) { restoreDraft(); tell('Back to the current draft.'); }
    if (target.hasAttribute('data-suggest-passage')) {
      if (!selection || !state.can_suggest) return;
      if (active) { tell('Update the suggestion you are editing before adding another.', true); return; }
      if (!ensureClean()) return;
      passage = {...selection, base: {...state.content}, version: state.version};
      passageForm.querySelector('[data-passage-quote]').textContent = passage.text;
      passageForm.elements.replacement.value = passage.text; passageForm.elements.note.value = '';
      passageForm.hidden = false; passageForm.scrollIntoView({block: 'center', behavior:'instant'}); passageForm.elements.replacement.focus();
    }
    if (target.hasAttribute('data-cancel-passage')) {passageForm.hidden = true; passage = null;}
  });
  passageForm.addEventListener('submit', async event => {
    event.preventDefault(); if (!passage || !ensureClean()) return;
    const proposed = {...passage.base};
    proposed[passage.field] = proposed[passage.field].slice(0, passage.start) + passageForm.elements.replacement.value + proposed[passage.field].slice(passage.end);
    const values = new URLSearchParams({action:'suggest', version:passage.version, title:proposed.title, dek:proposed.subtitle, markdown:proposed.markdown, review_note:passageForm.elements.note.value});
    if (await send(values, passageForm, 'suggest')) {passageForm.hidden = true; passage = null;}
  });
  form.addEventListener('submit', async event => {
    if (currentMode() !== 'suggest' || event.submitter?.getAttribute('formaction')) return;
    event.preventDefault();
    const proposed = content();
    const action = active ? 'rebase_suggestion' : 'suggest';
    const values = new URLSearchParams({action, version:active ? activeVersion : form.elements.version.value, title:proposed.title, dek:proposed.subtitle, markdown:proposed.markdown, review_note:form.elements.review_note.value});
    if (active) {values.set('review_id',active.suggestion.id); values.set('review_version',active.suggestion.version);}
    await send(values, form, action, proposed);
  });
  shell.addEventListener('submit', async event => {
    const reviewForm = event.target.closest('[data-review-form]'); if (!reviewForm) return;
    event.preventDefault(); const values = new URLSearchParams(new FormData(reviewForm));
    if (event.submitter?.name) values.set(event.submitter.name,event.submitter.value);
    if (active && values.get('review_id') === active.suggestion.id && !ensureClean()) return;
    await send(values, reviewForm, values.get('action'));
  });
  shell.addEventListener('keydown', event => {
    if (!(event.metaKey || event.ctrlKey)) return;
    if (event.altKey && event.key.toLowerCase() === 'm') {event.preventDefault();focusComment(selection);}
    if (event.key === 'Enter' && event.target.matches('[data-review-form] textarea')) {event.preventDefault();event.target.form.requestSubmit();}
  });
  const dialog = shell.querySelector('[data-changes-dialog]');
  shell.querySelector('[data-close-changes]').addEventListener('click',()=>dialog.close());
  shell.querySelector('[data-unsaved-diff]').addEventListener('click',async()=>{
    const body=dialog.querySelector('[data-changes-body]');body.textContent='Comparing your writing…';dialog.showModal();
    try {
      const response=await fetch(`${form.getAttribute('action')}/changes`,{method:'POST',redirect:'error',headers:{'Content-Type':'application/json','X-CSRF-Token':form.elements.csrf.value},body:JSON.stringify({version:form.elements.version.value,content:content()})});
      if(!response.ok)throw await responseError(response);
      const diffs=await response.json();body.replaceChildren();
      for(const diff of diffs){const section=document.createElement('section');section.className='suggestion-changes';const heading=document.createElement('h3');heading.textContent=diff.label;section.append(heading);for(const line of diff.lines){const el=document.createElement(line.kind==='added'?'ins':line.kind==='removed'?'del':'p');el.textContent=line.text;section.append(el);}body.append(section);}
      if(!diffs.length)body.textContent='No unsaved writing changes.';
    }catch(error){body.textContent=error.message;}
  });
  if (window.ResizeObserver) {
    const topbar=shell.querySelector('.editor-topbar');
    shell.style.setProperty('--review-tools-height','0px');
    const observer=new ResizeObserver(()=>{shell.style.setProperty('--editor-topbar-height',`${topbar.offsetHeight}px`);});observer.observe(topbar);
  }
  window.addEventListener('beforeunload',event=>{if(dirty()||unsentComments()||!passageForm.hidden){event.preventDefault();event.returnValue='';}});
  // Ordinary draft saves navigate intentionally; keep unload protection for links.
  form.addEventListener('submit',event=>{if(!event.defaultPrevented&&currentMode()!=='suggest'){baseline=content();settingsBaseline=formSnapshot();}});
  syncMode();
  if (state.suggestions.length && !new URLSearchParams(location.search).has('mode')) setReviewView(true, false);
  const selected=new URLSearchParams(location.search).get('suggestion');
  if(selected){const card=[...shell.querySelectorAll('[data-suggestion-id]')].find(el=>el.dataset.suggestionId===selected);if(card){card.classList.add('document-suggestion--selected');card.scrollIntoView({block:'nearest'});}}
})();
