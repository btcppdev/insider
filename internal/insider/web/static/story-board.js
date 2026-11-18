(() => {
  const dialog = document.querySelector('#new-story-dialog');
  document.querySelector('[data-new-story]')?.addEventListener('click', event => {
    if (!dialog?.showModal) return;
    event.preventDefault(); dialog.showModal();
  });
  document.querySelector('[data-close-story]')?.addEventListener('click', () => dialog.close());
  document.querySelector('[data-assign-me]')?.addEventListener('click', event => {
    const field = document.querySelector('[data-story-assignee]');
    field.value = event.currentTarget.dataset.assignMe;
    const stage = document.querySelector('select[name="stage"]');
    if (stage) stage.value = 'assigned';
    field.focus();
  });
  const board = document.querySelector('[data-story-board]');
  if (!board) return;
  let dragged = null, saving = false;
  const message = board.querySelector('[data-board-message]');
  const say = text => { message.textContent = text; message.hidden = false; };
  board.querySelectorAll('[draggable="true"]').forEach(card => {
    card.addEventListener('dragstart', event => {
      if (saving) { event.preventDefault(); return; }
      dragged = card; event.dataTransfer.effectAllowed = 'move';
      event.dataTransfer.setData('text/plain', card.dataset.boardCard);
      card.classList.add('board-card--dragging');
    });
    card.addEventListener('dragend', () => { dragged = null; card.classList.remove('board-card--dragging'); board.querySelectorAll('.story-lane--over').forEach(lane => lane.classList.remove('story-lane--over')); });
  });
  board.querySelectorAll('[data-story-lane]').forEach(lane => {
    const allowed = ['idea', 'assigned'].includes(lane.dataset.storyLane);
    lane.addEventListener('dragover', event => { if (!dragged || saving || !allowed) return; event.preventDefault(); event.dataTransfer.dropEffect = 'move'; lane.classList.add('story-lane--over'); });
    lane.addEventListener('dragleave', event => { if (!lane.contains(event.relatedTarget)) lane.classList.remove('story-lane--over'); });
    lane.addEventListener('drop', async event => {
      if (!dragged || saving || !allowed) return;
      event.preventDefault(); lane.classList.remove('story-lane--over');
      const card = dragged, stage = lane.dataset.storyLane;
      if (stage === card.dataset.stage) return;
      saving = true; say('Moving story…');
      try {
        const response = await fetch(`/studio/board/${encodeURIComponent(card.dataset.boardCard)}/move`, {
          method: 'POST', headers: { 'Accept': 'application/json' },
          body: new URLSearchParams({ csrf: board.dataset.csrf, version: card.dataset.version, stage })
        });
        if (!response.ok) { say((await response.text()).slice(0, 500)); return; }
        if (!response.headers.get('content-type')?.includes('application/json')) { say('Your session changed. Reload the board to continue.'); return; }
        window.location.reload();
      } catch { say('The story could not be moved. Reload the board before trying again.'); }
      finally { saving = false; }
    });
  });
})();
