// Home: J/K move between asks, Space peeks, Enter opens GitHub, Esc goes
// back. The server pushes home's version; a new one swaps the page body in
// place, keeping what was selected and peeked.
(() => {
  'use strict';
  const home = document.getElementById('home');
  const find = document.getElementById('find');
  let selected = null; // data-id of the selected ask

  const items = () => Array.from(home.querySelectorAll('.nav'));
  const current = () => items().find((el) => el.dataset.id === selected) || null;
  const peekOf = (el) => el.querySelector('.peek');

  function select(el) {
    for (const it of items()) it.classList.toggle('sel', it === el);
    selected = el ? el.dataset.id : null;
    if (el) {
      el.focus({ preventScroll: true });
      el.scrollIntoView({ block: 'nearest' });
    }
  }

  function setPeek(el, open) {
    const peek = peekOf(el);
    const toggle = el.querySelector('.peek-toggle');
    if (!peek || !toggle) return;
    peek.hidden = !open;
    toggle.setAttribute('aria-expanded', String(open));
    el.classList.toggle('open', open);
  }

  function togglePeek(el) {
    const peek = peekOf(el);
    if (peek) setPeek(el, peek.hidden);
  }

  home.addEventListener('click', (e) => {
    const toggle = e.target.closest('.peek-toggle');
    if (!toggle) return;
    const el = toggle.closest('.nav');
    for (const it of items()) it.classList.toggle('sel', it === el);
    selected = el.dataset.id;
    togglePeek(el);
  });

  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      find.focus();
      find.select();
      return;
    }
    const typing = e.target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (e.key === 'Escape') {
      if (typing) { e.target.blur(); return; }
      const el = current();
      if (el && peekOf(el) && !peekOf(el).hidden) setPeek(el, false);
      else { select(null); if (document.activeElement) document.activeElement.blur(); }
      return;
    }
    if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
    // A focused button or link handles its own Space and Enter.
    const native = e.target.closest && e.target.closest('button, a, summary');
    const list = items();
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
        if (native || !el) return;
        e.preventDefault();
        togglePeek(el);
        break;
      }
      case 'Enter': {
        const el = current();
        if (native || !el || !el.dataset.href) return;
        e.preventDefault();
        window.open(el.dataset.href, '_blank', 'noopener,noreferrer');
        break;
      }
    }
  });

  // Live refresh.
  const version = () => {
    const stack = home.querySelector('.stack');
    return stack ? stack.dataset.v : '';
  };
  let loading = false;
  async function reload() {
    if (loading) return;
    loading = true;
    try {
      const res = await fetch('/home', { headers: { Accept: 'text/html' }, cache: 'no-store' });
      if (!res.ok) return;
      const html = await res.text();
      const open = new Set(items().filter((el) => peekOf(el) && !peekOf(el).hidden).map((el) => el.dataset.id));
      const doneOpen = !!home.querySelector('#done-today[open]');
      const hadFocus = home.contains(document.activeElement);
      home.innerHTML = html;
      for (const el of items()) if (open.has(el.dataset.id)) setPeek(el, true);
      const done = home.querySelector('#done-today');
      if (done && doneOpen) done.open = true;
      const el = current();
      if (el) {
        el.classList.add('sel');
        if (hadFocus) el.focus({ preventScroll: true });
      } else {
        selected = null;
      }
    } finally {
      loading = false;
    }
  }

  if ('EventSource' in window) {
    const events = new EventSource('/events');
    events.addEventListener('version', (e) => {
      if (e.data && e.data !== version()) reload();
    });
  }
})();
