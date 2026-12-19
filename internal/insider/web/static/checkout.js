(() => {
  const form = document.querySelector('[data-reader-checkout]');
  if (form) {
    const error = form.querySelector('[data-checkout-error]');
    const signin = form.querySelector('[data-checkout-signin]');
    const resumePrefix = 'insider-checkout-resume:';
    const action = new URL(form.dataset.checkoutAction || form.action, location.origin).pathname;
    let resumed = false;
    let resumeQuote = null;
    let busy = false;
    let restore = () => {};
    window.addEventListener('pageshow', event => { if (event.persisted) restore(); });
    const syncTerm = () => {
      const monthly = form.querySelector('[name="term"]:checked')?.value === 'monthly';
      const benefit = form.querySelector('[data-annual-benefit]');
      if (benefit) benefit.hidden = monthly;
      const price = document.querySelector('[data-checkout-price]');
      if (price) price.textContent = monthly ? '$21' : '$210';
      const period = document.querySelector('[data-checkout-period]');
      if (period) period.textContent = monthly ? '/ month' : '/ year';
      const renewal = form.querySelector('[data-checkout-renewal]');
      if (renewal) renewal.textContent = monthly ? '$21/month' : '$210/year';
      if (form.querySelector('[name="term"]')) { const url = new URL(location.href); url.searchParams.set('term', monthly ? 'monthly' : 'annual'); history.replaceState(null,'',url); }
    };
    form.addEventListener('change', syncTerm);
    const startSignIn = (body, button) => {
      const back = new URL(location.href);
      back.searchParams.delete('checkout_resume');
      try {
        const nonce = crypto.randomUUID();
        sessionStorage.setItem(resumePrefix + nonce, JSON.stringify({
          person: form.dataset.person, action,
          term: body.get('term'), provider: button.value, recurring: form.dataset.recurring,
          returnTo: body.get('return_to'), id: body.get('request_id'),
          expires: body.get('quote_expires_at'), until: Date.now() + 10 * 60 * 1000
        }));
        back.searchParams.set('checkout_resume', nonce);
      } catch (_) { /* Without storage, sign in and review the selection. */ }
      button.textContent = 'Continuing with bitcoin++…';
      location.assign(`/auth/login?return_to=${encodeURIComponent(back.pathname + back.search)}`);
    };
    form.addEventListener('submit', async (event) => {
      if (!event.submitter || busy) { event.preventDefault(); return; }
      // Anonymous readers verify email on Insider; the server stores their offer.
      if (!form.dataset.person) {
        window.insiderFunnel?.('offer_selected', form.querySelector('[name=term]:checked')?.value || 'article', event.submitter.value);
        return;
      }
      event.preventDefault();
      const button = event.submitter;
      const body = new URLSearchParams(new FormData(form));
      body.set(button.name, button.value);
      const choice = `${form.dataset.person}:${action}:${body.get('term') || 'article'}:${button.value}:${form.dataset.recurring}:${body.get('return_to') || '/account'}`;
      const key = `insider-checkout:${choice}`;
      // A retry or reload uses the same quote and key, including after a lost
      // response. Changing the payment choice is a distinct immutable quote.
      try {
        const saved = JSON.parse(sessionStorage.getItem(key) || 'null');
        if (saved?.id && saved.id !== form.dataset.restart && Date.parse(saved.expires) > Date.now()) {
          body.set('request_id', saved.id); body.set('quote_expires_at', saved.expires);
        } else {
          body.set('request_id', crypto.randomUUID());
          sessionStorage.setItem(key, JSON.stringify({ id: body.get('request_id'), expires: body.get('quote_expires_at') }));
        }
      } catch (_) { body.set('request_id', `${body.get('request_id')}-${button.value}-${body.get('term') || 'article'}`); }
      if (resumeQuote) {
        body.set('request_id', resumeQuote.id); body.set('quote_expires_at', resumeQuote.expires);
        try { sessionStorage.setItem(key, JSON.stringify(resumeQuote)); } catch (_) {}
      }
      resumeQuote = null;
      busy = true;
      const controls = [...form.querySelectorAll('button, input[type="radio"]')];
      controls.forEach(el => el.disabled = true);
      const label = button.innerHTML;
      restore = () => { controls.forEach(el => el.disabled = false); button.innerHTML = label; busy = false; };
      button.textContent = 'Opening secure checkout…'; error.hidden = true; signin.hidden = true;
      window.insiderFunnel?.('offer_selected', body.get('term') || 'article', button.value);
      if (!form.dataset.person) { startSignIn(body, button); return; }
      const controller = new AbortController();
      const timeout = setTimeout(() => controller.abort(), 30000);
      try {
        const response = await fetch(action, { method: 'POST', body, headers: { Accept: 'application/json' }, redirect: 'error', signal:controller.signal });
        if (response.status === 401) {
          const back = new URL(location.href);
          back.searchParams.delete('checkout_resume');
          if (!resumed) {
            // Only an explicit payment click creates this one-use intent. A
            // URL alone cannot resume a purchase, and OAuth supplies fresh CSRF.
            startSignIn(body, button);
            return;
          }
          signin.href = `/auth/login?return_to=${encodeURIComponent(back.pathname + back.search)}`;
          signin.hidden = false;
          throw new Error('We couldn’t restore your sign-in. Please sign in to continue.');
        }
        if (!response.ok) {
          const message = await response.text();
          throw new Error(message.length < 350 && !message.includes('<') ? message.trim() : 'Checkout could not be opened. Please try again.');
        }
        const result = await response.json();
        const target = new URL(result.checkout_url, location.origin);
        if (target.origin !== location.origin && target.protocol !== 'https:') throw new Error('Checkout could not be opened.');
        location.assign(target.href);
      } catch (err) {
        error.textContent = err instanceof TypeError || err.name === 'AbortError' ? 'We couldn’t reach checkout. Retry here to resume the same payment. If your sign-in expired, sign in again.' : err.message;
        error.hidden = false; restore();
      } finally { clearTimeout(timeout); }
    });
    const back = new URL(location.href);
    const signupProvider = form.dataset.signupProvider;
    if (signupProvider && form.dataset.person) {
      // Only a confirmed, unexpired server intent for this signed-in person
      // supplies these attributes. The URL alone cannot authorize a checkout.
      resumeQuote = { id: form.elements.request_id.value, expires: form.elements.quote_expires_at.value };
      back.searchParams.delete('verified_signup');
      back.searchParams.set('return_to', form.elements.return_to.value);
      if (form.elements.article) back.searchParams.set('article', form.elements.article.value);
      else back.searchParams.set('term', form.querySelector('[name="term"]:checked').value);
      history.replaceState(null, '', back.pathname + back.search);
      const button = [...form.querySelectorAll('button[name=payment_provider]')].find(el => el.value === signupProvider);
      if (button) form.requestSubmit(button);
    }
    const nonce = signupProvider ? null : back.searchParams.get('checkout_resume');
    if (nonce) {
      back.searchParams.delete('checkout_resume');
      history.replaceState(null, '', back.pathname + back.search);
      let intent;
      try {
        const key = resumePrefix + nonce;
        intent = JSON.parse(sessionStorage.getItem(key) || 'null');
        sessionStorage.removeItem(key);
      } catch (_) { /* An unavailable or consumed intent requires another click. */ }
      const fields = new URLSearchParams(new FormData(form));
      const button = [...form.querySelectorAll('button[name="payment_provider"]')].find(el => el.value === intent?.provider);
      if (intent && button && !button.disabled && form.dataset.person && (intent.person === '' || intent.person === form.dataset.person) &&
          intent.action === action && intent.term === fields.get('term') &&
          intent.recurring === form.dataset.recurring && intent.returnTo === fields.get('return_to') &&
          intent.id && intent.id !== form.dataset.restart && Date.parse(intent.expires) > Date.now() && intent.until > Date.now()) {
        resumed = true;
        resumeQuote = { id: intent.id, expires: intent.expires };
        form.requestSubmit(button);
      } else {
        error.textContent = 'Review your selection, then continue checkout.';
        error.hidden = false;
      }
    }
  }

  const payment = document.querySelector('[data-checkout-status]');
  if (!payment) return;
  const title = payment.querySelector('[data-payment-title]');
  const message = payment.querySelector('[data-payment-message]');
  const invoice = payment.querySelector('[data-payment-invoice]');
  const retry = payment.querySelector('[data-payment-retry]');
  const qr = payment.querySelector('[data-payment-qr]');
  const wallet = payment.querySelector('[data-payment-wallet]');
  const copy = payment.querySelector('[data-payment-copy]');
  const restart = payment.querySelector('[data-payment-restart]');
  const signin = payment.querySelector('[data-payment-signin]');
  let timer, tick, current = null, polling = false, started = Date.now(), failures = 0;
  const clearInvoice = () => { current = null; invoice.hidden = true; wallet.removeAttribute('href'); qr.removeAttribute('src'); clearInterval(tick); };
  const showInvoice = (state) => {
    if (!/^lnbc[0-9a-z]+$/i.test(state.payment_request || '') || !/^[A-Za-z0-9+/=]+$/.test(state.qr_png || '') || state.qr_png.length > 60000 || Date.parse(state.expires_at) <= Date.now()) { clearInvoice(); return; }
    current = state;
    qr.src = `data:image/png;base64,${state.qr_png}`;
    wallet.href = `lightning:${state.payment_request}`;
    payment.querySelector('[data-payment-amount]').textContent = `${Number(state.amount_sats).toLocaleString()} sats`;
    payment.querySelector('[data-payment-request]').textContent = state.payment_request;
    invoice.hidden = false;
    clearInterval(tick);
    const countdown = () => {
      const seconds = Math.max(0, Math.ceil((Date.parse(state.expires_at) - Date.now()) / 1000));
      payment.querySelector('[data-payment-expiry]').textContent = `Invoice expires in ${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
      if (!seconds) { clearInvoice(); title.textContent = 'Checking your payment.'; message.textContent = 'This invoice has expired. Checking whether payment arrived.'; }
    };
    countdown(); tick = setInterval(countdown, 1000);
  };
  const poll = async () => {
    if (polling) return;
    polling = true; clearTimeout(timer); retry.hidden = true;
    let again = true;
    try {
      const response = await fetch(payment.dataset.checkoutStatus, { headers: { Accept: 'application/json' }, cache: 'no-store', redirect: 'error' });
      if (response.status === 401) { clearInvoice(); title.textContent = 'Sign in to continue.'; message.textContent = 'Your payment is saved. Sign in again to check it.'; signin.href = `/auth/login?return_to=${encodeURIComponent(location.pathname + location.search)}`; signin.hidden = false; again = false; return; }
      if (!response.ok) throw new Error('status unavailable');
      const state = await response.json(); failures = 0;
      if (state.description) payment.querySelector('[data-payment-description]').textContent = `${state.description} · ${new Intl.NumberFormat('en-US', {style:'currency',currency:'USD'}).format(state.amount_cents / 100)}`;
      if (state.ready === true && /^\/(?:p\/[^/\\?#]+|account)$/.test(state.return_to || '')) {
        clearInvoice(); title.textContent = 'You’re in.'; message.textContent = 'Opening your access…'; location.replace(state.return_to); again = false; return;
      }
      if (state.payment_request) {
        title.textContent = 'Pay with Lightning.'; message.textContent = 'Scan with your wallet. This page updates automatically.'; showInvoice(state);
      } else {
        clearInvoice();
        if (['expired', 'refunded', 'cancelled', 'canceled', 'closed'].includes(state.status)) {
          title.textContent = state.status === 'expired' ? 'This invoice has expired.' : 'This checkout is closed.';
          message.textContent = 'If you already sent a payment, check again before starting another checkout.';
          again = false; retry.hidden = false;
          if (state.status === 'expired' && state.restart_url?.startsWith('/checkout?')) { restart.href = state.restart_url; restart.hidden = false; }
        } else {
          title.textContent = state.status === 'paid' ? 'Payment confirmed.' : 'Confirming your access.';
          message.textContent = 'We’ll take you back as soon as your access is ready. There’s no need to pay again.';
        }
      }
    } catch (_) {
      failures++;
      message.textContent = '';
      if (failures >= 3) { clearInvoice(); retry.hidden = false; again = false; }
    } finally {
      polling = false;
      // Cover the twenty-minute invoice window plus settlement confirmation.
      if (again && Date.now() - started < 25 * 60 * 1000) timer = setTimeout(poll, 3000);
      else if (again) { clearInvoice(); retry.hidden = false; message.textContent = 'Confirmation is taking longer than usual. Check again or contact us before paying again.'; }
    }
  };
  copy.addEventListener('click', async () => {
    if (!current || Date.parse(current.expires_at) <= Date.now()) return;
    try { await navigator.clipboard.writeText(current.payment_request); copy.textContent = 'Copied'; setTimeout(() => copy.textContent = 'Copy invoice', 1800); }
    catch (_) { copy.textContent = 'Select and copy the invoice below'; }
  });
  retry.addEventListener('click', () => { started = Date.now(); failures = 0; poll(); });
  window.addEventListener('pagehide', () => { clearTimeout(timer); clearInterval(tick); });
  window.addEventListener('pageshow', event => { if (event.persisted) { started = Date.now(); poll(); } });
  poll();
})();
