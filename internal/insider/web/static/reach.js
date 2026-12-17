(() => {
  const page = document.querySelector('[data-reach-token]');
  if (!page || navigator.doNotTrack === '1' || navigator.globalPrivacyControl === true) return;
  let sent = false;
  let timer;
  const check = () => {
    clearTimeout(timer);
    if (sent || document.visibilityState !== 'visible') return;
    timer = setTimeout(() => {
      if (sent || document.visibilityState !== 'visible') return;
      sent = true;
      // No cookies, account IDs, browser identifiers, referrers or storage.
      fetch('/events/article-view', {
        method: 'POST', credentials: 'omit', referrerPolicy: 'no-referrer',
        headers: {'Content-Type': 'application/json'}, keepalive: true,
        body: JSON.stringify({Token: page.dataset.reachToken, Kind: page.dataset.reachKind})
      }).catch(() => {});
    }, 1000);
  };
  document.addEventListener('visibilitychange', check);
  check();
})();
