(() => {
  'use strict';
  const form = document.getElementById('vehicle-order');
  if (!form) return;
  const rows = [...form.querySelectorAll('[data-vehicle-id]')];
  if (rows.length < 2) return;
  const drop = document.getElementById('vehicle-drop');
  const list = form.querySelector('ol');
  document.getElementById('vehicle-step-help').textContent = 'die Pfeilschaltflächen verwenden.';
  document.getElementById('vehicle-drag-help').hidden = false;
  let drag = null;

  function clearMarker() {
    drag.target?.classList.remove('drop-before', 'drop-after');
  }

  function place() {
    clearMarker();
    const bounds = list.getBoundingClientRect();
    drag.target = null;
    if (drag.x < bounds.left - 24 || drag.x > bounds.right + 24 ||
        drag.y < Math.max(0, bounds.top - 24) || drag.y > Math.min(innerHeight, bounds.bottom + 24)) return;
    const next = drag.others.find(row => {
      const rect = row.getBoundingClientRect();
      return drag.y < rect.top + rect.height / 2;
    });
    drag.target = next || drag.others.at(-1);
    drag.after = !next;
    drag.target.classList.add(drag.after ? 'drop-after' : 'drop-before');
  }

  function autoscroll() {
    const edge = 56;
    const delta = drag.y < edge ? drag.y - edge : Math.max(0, drag.y - innerHeight + edge);
    if (delta) {
      const before = scrollY;
      window.scrollBy(0, Math.sign(delta) * Math.min(16, Math.ceil(Math.abs(delta) / 4)));
      if (before !== scrollY) place();
    }
    drag.frame = requestAnimationFrame(autoscroll);
  }

  function finish(save = false) {
    if (!drag) return;
    const {grip, pointer, row, target, after, frame, events} = drag;
    clearMarker();
    drag = null;
    events.abort();
    cancelAnimationFrame(frame);
    row.classList.remove('drag-source');
    if (grip.hasPointerCapture(pointer)) grip.releasePointerCapture(pointer);
    if (!save || !target || (after ? target.nextElementSibling : target.previousElementSibling) === row) return;
    drop.value = `${row.dataset.vehicleId}:${target.dataset.vehicleId}:${after ? 'after' : 'before'}`;
    drop.disabled = false;
    try { form.requestSubmit(); }
    finally { drop.disabled = true; }
  }

  for (const row of rows) {
    const grip = row.querySelector('.vehicle-grip');
    grip.hidden = false;
    grip.addEventListener('contextmenu', event => event.preventDefault());
    grip.addEventListener('pointerdown', event => {
      if (drag || !event.isPrimary || event.button !== 0) return;
      event.preventDefault();
      const pointer = event.pointerId;
      grip.setPointerCapture(pointer);
      const events = new AbortController();
      const options = {signal: events.signal};
      drag = {grip, pointer, row, events, start: event.clientY, others: rows.filter(other => other !== row)};
      grip.addEventListener('pointermove', e => {
        if (e.pointerId !== pointer) return;
        if (e.pointerType === 'mouse' && !(e.buttons & 1)) { finish(); return; }
        drag.x = e.clientX;
        drag.y = e.clientY;
        if (!drag.frame) {
          if (Math.abs(drag.y - drag.start) < 6) return;
          row.classList.add('drag-source');
          drag.frame = requestAnimationFrame(autoscroll);
        }
        place();
      }, options);
      grip.addEventListener('pointerup', e => {
        if (e.pointerId !== pointer) return;
        if (drag.frame) { drag.x = e.clientX; drag.y = e.clientY; place(); }
        finish(true);
      }, options);
      for (const type of ['pointercancel', 'lostpointercapture']) {
        grip.addEventListener(type, e => { if (e.pointerId === pointer) finish(); }, options);
      }
      window.addEventListener('keydown', e => { if (e.key === 'Escape') finish(); }, options);
      for (const type of ['blur', 'resize', 'pagehide']) window.addEventListener(type, () => finish(), options);
    });
  }
})();
