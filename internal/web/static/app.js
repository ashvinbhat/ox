// Today: the card on top in full, every other card a row that opens to the
// same full card, then the runs. J/K move between rows, Space or a click on
// a row's words opens it, Enter runs its main button, Esc closes or steps
// back. /#card-<id> (from ⌘K) opens that card. When Today's version moves
// (the page's stream, or a change made here), the column and the dock's
// cards are swapped in, keeping open rows open.
(() => {
  'use strict';
  const today = document.getElementById('today');
  if (!today) return;
  let selected = null; // data-id of the selected row

  const shown = (el) => el.getClientRects().length > 0;
  const rows = () => Array.from(today.querySelectorAll('.nav')).filter(shown);
  const current = () => rows().find((el) => el.dataset.id === selected) || null;
  const fullOf = (row) => row.querySelector('.crow-full');

  function select(el) {
    for (const it of today.querySelectorAll('.nav')) it.classList.toggle('sel', it === el);
    selected = el ? el.dataset.id : null;
    if (el) {
      el.focus({ preventScroll: true });
      el.scrollIntoView({ block: 'nearest' });
    }
  }

  function setOpen(row, open) {
    const full = fullOf(row);
    if (!full) return;
    full.hidden = !open;
    row.classList.toggle('open', open);
    for (const b of row.querySelectorAll('[data-expand]')) b.setAttribute('aria-expanded', String(open));
  }
  const isOpen = (row) => { const f = fullOf(row); return !!f && !f.hidden; };

  today.addEventListener('click', (e) => {
    const row = e.target.closest('.nav');
    if (row) {
      for (const it of today.querySelectorAll('.nav')) it.classList.toggle('sel', it === row);
      selected = row.dataset.id;
    }
    const x = e.target.closest('[data-expand]');
    if (x && row) {
      e.preventDefault();
      setOpen(row, !isOpen(row));
    }
  });

  document.addEventListener('keydown', (e) => {
    if (document.querySelector('dialog[open]')) return;
    const typing = e.target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (e.key === 'Escape') {
      if (typing) { e.target.blur(); return; }
      const el = current();
      if (el && isOpen(el)) setOpen(el, false);
      else { select(null); if (document.activeElement) document.activeElement.blur(); }
      return;
    }
    if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
    const native = e.target.closest && e.target.closest('button, a, summary');
    const list = rows();
    const at = list.findIndex((el) => el.dataset.id === selected);
    switch (e.key) {
      case 'j': case 'J':
        if (!list.length) return;
        e.preventDefault();
        select(list[Math.min(at + 1, list.length - 1)]);
        break;
      case 'k': case 'K':
        if (!list.length) return;
        e.preventDefault();
        select(list[Math.max(at - 1, 0)]);
        break;
      case ' ': {
        const el = current();
        if (native || !el || !fullOf(el)) return;
        e.preventDefault();
        setOpen(el, !isOpen(el));
        break;
      }
      case 'Enter': {
        const el = current();
        if (native || !el) return;
        const main = el.matches('a') ? el : el.querySelector('.main');
        if (!main) return;
        e.preventDefault();
        main.click();
        break;
      }
    }
  });

  // Arriving at a card: ⌘K's /#card-<id>.
  function arrive() {
    const m = /^#card-(c[0-9]+)$/.exec(location.hash);
    if (!m) return;
    const el = document.getElementById('card-' + m[1]);
    if (!el) return;
    if (el.classList.contains('nav')) {
      select(el);
      setOpen(el, true);
    } else {
      el.scrollIntoView({ block: 'start' });
    }
  }
  window.addEventListener('hashchange', arrive);

  // Live refresh. Only the latest version matters; one fetch at a time. A
  // text being typed into a card (an answer, an edit) waits.
  const version = () => {
    const stack = today.querySelector('.stack');
    return stack ? stack.dataset.v : '';
  };
  let want = '';
  let loading = false;
  const busyTyping = () => {
    const a = document.activeElement;
    // A tick box has a value too, but nothing is being typed into it.
    const typing = a && today.contains(a) && a.matches('textarea, input:not([type=checkbox]):not([type=radio])') && a.value;
    return typing || today.querySelector('.editing');
  };
  async function reload(force) {
    if (loading) return;
    if (busyTyping()) { setTimeout(() => reload(force), 3000); return; }
    loading = true;
    try {
      const track = new URLSearchParams(location.search).get('track') || '';
      const res = await fetch('/home' + (track ? '?track=' + encodeURIComponent(track) : ''), { cache: 'no-store' });
      if (!res.ok) return;
      const html = await res.text();
      const open = new Set(rows().filter(isOpen).map((el) => el.dataset.id));
      const finished = !!today.querySelector('#finished[open]');
      // The Start box stays as he left it: words, the track picked, focus.
      const start = today.querySelector('#start');
      const inStart = start && start.contains(document.activeElement) ? document.activeElement : null;
      const keepStart = start && (inStart || Array.from(start.querySelectorAll('input, select')).some((f) => f.value));
      const hadFocus = today.contains(document.activeElement) && !inStart;
      today.innerHTML = html;
      const fresh = today.querySelector('#start');
      if (keepStart && fresh) {
        fresh.replaceWith(start);
        if (inStart) inStart.focus({ preventScroll: true });
      }
      for (const el of today.querySelectorAll('.nav')) if (open.has(el.dataset.id)) setOpen(el, true);
      const f = today.querySelector('#finished');
      if (f && finished) f.open = true;
      const el = current();
      if (el) {
        el.classList.add('sel');
        if (hadFocus) el.focus({ preventScroll: true });
      } else {
        selected = null;
      }
      await reloadDock();
    } finally {
      loading = false;
      if (want && want !== version()) { const w = want; want = ''; if (w !== version()) reload(); }
    }
  }

  async function reloadDock() {
    const dc = document.getElementById('dock-cards');
    if (!dc) return;
    const track = document.getElementById('dock').dataset.track || '';
    const res = await fetch('/dock' + (track ? '?track=' + encodeURIComponent(track) : ''), { cache: 'no-store' });
    if (!res.ok) return;
    const open = new Set(Array.from(dc.querySelectorAll('.dcard details[open]')).map((d) => d.closest('.dcard').dataset.id));
    const keeps = dc.querySelector('.dock-keeps[open]');
    dc.innerHTML = await res.text();
    for (const li of dc.querySelectorAll('.dcard')) if (open.has(li.dataset.id)) li.querySelector('details').open = true;
    if (keeps && dc.querySelector('.dock-keeps')) dc.querySelector('.dock-keeps').open = true;
  }
  // A turn ended in the dock: what the chat keeps may have changed.
  document.addEventListener('ox:dock', () => { reloadDock(); });

  document.addEventListener('ox:version', (e) => {
    if (e.detail && e.detail !== version()) {
      want = e.detail;
      reload();
    }
  });
  document.addEventListener('ox:changed', () => reload(true));

  arrive();
})();
