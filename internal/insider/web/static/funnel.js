(() => {
  const page = document.querySelector('[data-funnel-token]');
  if (!page || !page.dataset.funnelToken) return;
  const sent = new Set();
  const send = (stage, offer = '', provider = '') => {
    const key = `${stage}:${offer}:${provider}`;
    if (sent.has(key)) return;
    sent.add(key);
    const body = JSON.stringify({Token:page.dataset.funnelToken,Kind:page.dataset.funnelKind,Stage:stage,Offer:offer,Provider:provider});
    fetch('/events/reader', {method:'POST',headers:{'Content-Type':'application/json'},body,keepalive:true})
      .then(response=>{if(!response.ok) sent.delete(key);}).catch(()=>{sent.delete(key);});
  };
  window.insiderFunnel = send;
  const stage = {paywall:'paywall_view',checkout:'checkout_view',article:'article_opened'}[page.dataset.funnelKind];
  const target = document.querySelector({paywall:'.paywall',checkout:'.checkout-card',article:'.article-header'}[page.dataset.funnelKind]);
  if (target && stage) {
    const observer = new IntersectionObserver(entries=>{if(entries.some(e=>e.isIntersecting)){send(stage);observer.disconnect();}},{threshold:0.1});
    observer.observe(target);
  }
  document.addEventListener('click', event=>{
    const a=event.target.closest('a[data-funnel-offer]');
    if(a) send('offer_selected',a.dataset.funnelOffer);
  });
})();
