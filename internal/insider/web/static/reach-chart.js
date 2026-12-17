(() => {
  const chart = document.querySelector('[data-reach-chart]');
  if (!chart) return;
  const bars = [...chart.querySelectorAll('.reach-bar')];
  const output = chart.querySelector('[data-reach-day]');
  const select = (bar) => {
    bars.forEach((item) => {
      item.classList.toggle('is-selected', item === bar);
      item.tabIndex = item === bar ? 0 : -1;
    });
    output.textContent = `${bar.dataset.day} · ${bar.dataset.count}`;
  };
  bars.forEach((bar, index) => {
    bar.addEventListener('pointerenter', () => select(bar));
    bar.addEventListener('click', () => select(bar));
    bar.addEventListener('focus', () => select(bar));
    bar.addEventListener('keydown', (event) => {
      let next;
      if (event.key === 'ArrowRight') next = Math.min(index + 1, bars.length - 1);
      if (event.key === 'ArrowLeft') next = Math.max(index - 1, 0);
      if (event.key === 'Home') next = 0;
      if (event.key === 'End') next = bars.length - 1;
      if (next === undefined) return;
      event.preventDefault();
      bars[next].focus();
    });
  });
})();
