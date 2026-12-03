// Home: J/K move between items, Space peeks, Enter runs the item's first
// action, Esc goes back. ⌘K is jump.js's. Home opened at an item (/?at=,
// from the rail or ⌘K) selects it with its peek open; /#done-today opens
// Done today. "Not needed" asks why (optional) before it drops;
// a drop or snooze shows an Undo toast. The server pushes home's version; a
// new one swaps the page body in place, keeping what was selected and peeked.
(() => {
  'use strict';
  const home = document.getElementById('home');
  const toast = document.getElementById('toast');
  const tokenMeta = document.querySelector('meta[name="ox-token"]');
  const token = tokenMeta ? tokenMeta.content : '';
  let selected = null; // data-id of the selected item
  let after = -1; // where the acted-on item was, to select its neighbour

  const shown = (el) => el.getClientRects().length > 0;
  const items = () => Array.from(home.querySelectorAll('.nav')).filter(shown);
  const current = () => items().find((el) => el.dataset.id === selected) || null;
  const peekOf = (el) => el.querySelector('.peek');

  function select(el) {
    for (const it of home.querySelectorAll('.nav')) it.classList.toggle('sel', it === el);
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

  // Actions.
  const undoOf = { snooze: 'unsnooze', drop: 'undrop' };
  const saidOf = { snooze: 'Snoozed for a day.', drop: 'Marked not needed.', unsnooze: 'Back on your list.', undrop: 'Back on your list.' };

  async function post(id, what, reason) {
    const res = await fetch('/act', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
      body: JSON.stringify({ id, do: what, reason: reason || '' }),
      cache: 'no-store',
    });
    if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
  }

  let toastTimer = 0;
  function say(text, undo) {
    toast.querySelector('.toast-text').textContent = text;
    const btn = toast.querySelector('.toast-undo');
    btn.hidden = !undo;
    btn.onclick = undo || null;
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { toast.hidden = true; }, undo ? 8000 : 4000);
  }

  // act hides the item at once (a page build takes a moment on the server),
  // and shows it again if the server says no.
  async function act(id, what, reason) {
    const list = items();
    after = list.findIndex((el) => el.dataset.id === id);
    const el = list[after];
    if (el) el.hidden = true;
    try {
      await post(id, what, reason);
    } catch (err) {
      after = -1;
      if (el) el.hidden = false;
      say("Couldn't do that: " + err.message);
      return;
    }
    const undo = undoOf[what];
    say(saidOf[what], undo ? async () => {
      try {
        await post(id, undo, '');
        selected = id;
        say(saidOf[undo]);
      } catch (err) {
        say("Couldn't undo: " + err.message);
      }
      reload();
    } : null);
    reload();
  }

  // whyBox asks for an optional reason before a drop: Enter drops, Esc
  // cancels.
  let pending = false;
  function whyBox(btn) {
    const item = btn.closest('[data-id]');
    if (!item || item.querySelector('.why')) return;
    const box = document.createElement('div');
    box.className = 'why';
    const label = document.createElement('label');
    label.className = 'sr';
    label.textContent = 'Why is it not needed? (optional)';
    const input = document.createElement('input');
    input.type = 'text';
    input.maxLength = 300;
    input.placeholder = 'Why not? (optional)';
    input.id = 'why-' + Math.random().toString(36).slice(2);
    label.htmlFor = input.id;
    const go = document.createElement('button');
    go.type = 'button';
    go.className = 'btn act main';
    go.textContent = 'Drop it';
    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'btn act';
    cancel.textContent = 'Cancel';
    const close = () => {
      box.remove();
      if (pending) { pending = false; reload(); }
    };
    const submit = () => { const r = input.value; close(); act(item.dataset.id, 'drop', r); };
    go.addEventListener('click', submit);
    cancel.addEventListener('click', () => { close(); btn.focus(); });
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); submit(); }
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); btn.focus(); }
    });
    box.append(label, input, go, cancel);
    btn.closest('.actions').after(box);
    input.focus();
  }

  function run(btn) {
    const item = btn.closest('[data-id]');
    if (!item) return;
    if (btn.hasAttribute('data-why')) whyBox(btn);
    else act(item.dataset.id, btn.dataset.act, '');
  }

  home.addEventListener('click', (e) => {
    const actBtn = e.target.closest('button[data-act]');
    if (actBtn) { run(actBtn); return; }
    const el = e.target.closest('.nav');
    if (el) {
      for (const it of home.querySelectorAll('.nav')) it.classList.toggle('sel', it === el);
      selected = el.dataset.id;
    }
    const toggle = e.target.closest('.peek-toggle');
    if (toggle && el) togglePeek(el);
  });

  document.addEventListener('keydown', (e) => {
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
        if (native || !el) return;
        const main = el.querySelector('.act.main');
        if (!main) return;
        e.preventDefault();
        if (main.matches('button[data-act]')) run(main);
        else main.click();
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
    // A reason being typed isn't swapped away; the box reloads on close.
    if (home.querySelector('.why')) { pending = true; return; }
    if (loading) return;
    loading = true;
    try {
      const res = await fetch('/home', { headers: { Accept: 'text/html' }, cache: 'no-store' });
      if (!res.ok) return;
      const html = await res.text();
      const open = new Set(items().filter((el) => peekOf(el) && !peekOf(el).hidden).map((el) => el.dataset.id));
      const doneOpen = !!home.querySelector('#done-today[open]');
      const hadFocus = home.contains(document.activeElement) || after >= 0;
      home.innerHTML = html;
      for (const el of home.querySelectorAll('.nav')) if (open.has(el.dataset.id)) setPeek(el, true);
      const done = home.querySelector('#done-today');
      if (done && doneOpen) done.open = true;
      let el = current();
      if (!el && after >= 0) {
        const list = items();
        el = list[Math.min(after, list.length - 1)] || null;
      }
      after = -1;
      if (el) {
        for (const it of home.querySelectorAll('.nav')) it.classList.toggle('sel', it === el);
        selected = el.dataset.id;
        if (hadFocus) el.focus({ preventScroll: true });
      } else {
        selected = null;
      }
    } finally {
      loading = false;
    }
  }

  // Arriving at one item, or at Done today.
  const at = new URLSearchParams(location.search).get('at');
  if (at) {
    const el = Array.from(home.querySelectorAll('.nav')).find((n) => n.dataset.id === at);
    if (el) {
      select(el);
      setPeek(el, true);
    }
    history.replaceState(null, '', '/');
  }
  if (location.hash === '#done-today') {
    const done = home.querySelector('#done-today');
    if (done) {
      done.open = true;
      done.scrollIntoView({ block: 'start' });
    }
  }

  if ('EventSource' in window) {
    const events = new EventSource('/events');
    events.addEventListener('version', (e) => {
      if (e.data && e.data !== version()) reload();
    });
  }
})();
