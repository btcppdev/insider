(() => {
  'use strict';
  let term = 'annual';
  let method = 'both';
  let selectedPayment = 'card';
  let toastTimer;
  const notesKey = 'insider-signup-flow-review-v2';
  const status = document.getElementById('review-status');
  const toast = (message) => {
    const target = document.getElementById('toast');
    target.textContent = message;
    target.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { target.hidden = true; }, 7000);
  };
  const update = () => {
    const annual = term === 'annual';
    document.querySelectorAll('[data-term]').forEach(button => button.setAttribute('aria-pressed', String(button.dataset.term === term)));
    document.querySelectorAll('[data-method]').forEach(button => button.setAttribute('aria-pressed', String(button.dataset.method === method)));
    document.querySelectorAll('[data-price]').forEach(node => { node.textContent = annual ? '$210' : '$21'; });
    document.querySelectorAll('[data-period]').forEach(node => { node.textContent = annual ? ' / year' : ' / month'; });
    document.querySelectorAll('[data-renewal]').forEach(node => { node.textContent = annual ? '$210/year' : '$21/month'; });
    document.querySelectorAll('[data-sats]').forEach(node => { node.textContent = annual ? '210,000 sats' : '21,000 sats'; });
    document.querySelectorAll('[data-annual]').forEach(node => { node.hidden = !annual; });
    document.querySelectorAll('[data-fixed-term]').forEach(node => { node.textContent = annual ? 'year' : 'month'; });
    document.querySelectorAll('[data-plan-name]').forEach(node => { node.textContent = annual ? 'Yearly' : 'Monthly'; });
    document.querySelectorAll('[data-branch]').forEach(node => { node.hidden = method !== 'both' && node.dataset.branch !== method; });
    document.querySelector('[data-receipt-method]').textContent = method === 'both' ? 'Card or Lightning' : method === 'card' ? 'Card' : 'Lightning';
  };
  const jump = (id) => {
    const target = document.getElementById(id);
    if (!target) return;
    if (target.hidden && target.dataset.branch) { method = target.dataset.branch; update(); }
    document.querySelectorAll('.is-highlighted').forEach(node => node.classList.remove('is-highlighted'));
    target.classList.add('is-highlighted');
    target.setAttribute('tabindex', '-1');
    target.focus({preventScroll: true});
    target.scrollIntoView({block: 'start'});
    status.textContent = 'Preview: ' + target.dataset.label;
  };
  document.querySelectorAll('[data-term]').forEach(button => button.addEventListener('click', () => {
    term = button.dataset.term;
    update();
    status.textContent = 'Showing ' + (term === 'annual' ? 'yearly' : 'monthly') + ' membership.';
  }));
  document.querySelectorAll('[data-method]').forEach(button => button.addEventListener('click', () => {
    method = button.dataset.method;
    if (method !== 'both') selectedPayment = method;
    update();
    status.textContent = 'Payment screens: ' + method + '.';
  }));
  document.querySelectorAll('[data-jump]').forEach(button => button.addEventListener('click', () => jump(button.dataset.jump)));
  document.querySelectorAll('[data-payment-choice]').forEach(button => button.addEventListener('click', () => {
    selectedPayment = button.dataset.paymentChoice;
    if (method !== 'both') { method = selectedPayment; update(); }
    jump('screen-email');
  }));
  document.querySelector('[data-to-payment]').addEventListener('click', () => jump(selectedPayment === 'lightning' ? 'screen-lightning' : 'screen-card'));
  document.querySelector('[data-resume-card]')?.addEventListener('click', () => jump('screen-card'));
  document.querySelectorAll('[data-explain]').forEach(button => button.addEventListener('click', () => toast(button.dataset.explain)));
  document.querySelector('[data-article-purchase]').addEventListener('click', () => toast('This board follows membership. An article purchase follows the same email-confirmation steps, then a one-time $2.10 checkout.'));
  document.querySelector('[data-copy-invoice]').addEventListener('click', () => toast('Preview only: there is no payable invoice to copy.'));

  let savedNotes = {};
  try { savedNotes = JSON.parse(localStorage.getItem(notesKey) || '{}') || {}; } catch (_) {}
  document.querySelectorAll('.study').forEach(study => {
    const label = document.createElement('label');
    label.className = 'note-field';
    label.hidden = true;
    label.append('Review note · saved in this browser');
    const input = document.createElement('textarea');
    input.dataset.noteFor = study.id;
    input.setAttribute('aria-label', 'Review note for ' + study.dataset.label);
    input.placeholder = 'What should change on this screen?';
    if (typeof savedNotes[study.id] === 'string') input.value = savedNotes[study.id];
    input.addEventListener('input', () => {
      const notes = {};
      document.querySelectorAll('[data-note-for]').forEach(field => { if (field.value.trim()) notes[field.dataset.noteFor] = field.value; });
      try { localStorage.setItem(notesKey, JSON.stringify(notes)); }
      catch (_) { status.textContent = 'Browser storage is unavailable. Copy your notes before closing this page.'; }
    });
    label.append(input);
    study.append(label);
  });
  document.getElementById('notes-toggle').addEventListener('click', event => {
    const show = event.currentTarget.getAttribute('aria-pressed') !== 'true';
    event.currentTarget.setAttribute('aria-pressed', String(show));
    event.currentTarget.textContent = show ? 'Hide review notes' : 'Add review notes';
    document.querySelectorAll('.note-field').forEach(field => { field.hidden = !show; });
  });
  document.getElementById('copy-notes').addEventListener('click', async () => {
    const lines = [];
    document.querySelectorAll('[data-note-for]').forEach(field => {
      if (field.value.trim()) lines.push(document.getElementById(field.dataset.noteFor).dataset.label + '\n' + field.value.trim());
    });
    if (!lines.length) { toast('Add a review note beside a screen first.'); return; }
    const content = 'Insider first-time signup review\n\n' + lines.join('\n\n');
    try { await navigator.clipboard.writeText(content); toast('Review notes copied. Paste them into our conversation.'); }
    catch (_) { toast('Clipboard access is unavailable. Select and copy your notes from their text boxes.'); }
  });
  update();
})();
