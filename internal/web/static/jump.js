// ⌘K, on home and on every chat: jump to a chat or an ask. Type to search,
// ↑ ↓ to move, Enter to open, Esc to close. The server ranks the results
// (GET /jump?q=) and says where each goes: a page, or a new chat about an
// ask that has none yet.
(() => {
  'use strict';
  const dlg = document.getElementById('jump');
  const tokenMeta = document.querySelector('meta[name="ox-token"]');
  const token = tokenMeta ? tokenMeta.content : '';

  // talk opens a new chat about an ask: an ask's Open when it has no
  // conversation yet. The rail's lines use it too.
  async function talk(ask) {
    const res = await fetch('/chats', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
      body: JSON.stringify({ ask }),
    });
    if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
    location.href = (await res.json()).url;
  }
  window.oxTalk = talk;

  if (!dlg) return;
  const q = document.getElementById('jump-q');
  const list = document.getElementById('jump-list');
  const none = document.getElementById('jump-none');
  const count = document.getElementById('jump-count');
  let results = [];
  let active = -1;
  let seq = 0;
  let timer = 0;
  let opener = null;

  function say(text) {
    none.textContent = text;
    none.hidden = !text;
  }

  function go(r) {
    const g = (r && r.go) || {};
    if (g.talk) {
      say('Opening a chat about it…');
      talk(g.talk).catch((e) => say("Couldn't open a chat: " + e.message));
      return;
    }
    if (!g.url) return;
    close();
    if (g.newTab) window.open(g.url, '_blank', 'noopener,noreferrer');
    else location.href = g.url;
  }

  function setActive(i) {
    active = i;
    for (const li of list.children) {
      const on = li.id === 'jump-opt-' + i;
      li.classList.toggle('on', on);
      li.setAttribute('aria-selected', String(on));
      if (on) li.scrollIntoView({ block: 'nearest' });
    }
    if (i >= 0) q.setAttribute('aria-activedescendant', 'jump-opt-' + i);
    else q.removeAttribute('aria-activedescendant');
  }

  function render() {
    list.textContent = '';
    results.forEach((r, i) => {
      const li = document.createElement('li');
      li.id = 'jump-opt-' + i;
      li.className = 'jump-opt';
      li.setAttribute('role', 'option');
      const chip = document.createElement('span');
      chip.className = 'chip ' + (r.tone || 'grey');
      chip.textContent = r.kind;
      const title = document.createElement('span');
      title.className = 'jump-title';
      title.textContent = r.title;
      li.append(chip, title);
      if (r.where) {
        const where = document.createElement('span');
        where.className = 'jump-where';
        where.textContent = r.where;
        li.append(where);
      }
      if (r.go && r.go.newTab) {
        const sr = document.createElement('span');
        sr.className = 'sr';
        sr.textContent = ' (opens in a new tab)';
        li.append(sr);
      }
      li.addEventListener('mousedown', (e) => e.preventDefault()); // keep the caret in the box
      li.addEventListener('click', () => go(r));
      li.addEventListener('mousemove', () => { if (active !== i) setActive(i); });
      list.append(li);
    });
    setActive(results.length ? 0 : -1);
    say(results.length || !q.value.trim() ? '' : 'Nothing matches. Try fewer words.');
    count.textContent = results.length === 1 ? '1 result' : results.length + ' results';
  }

  async function search() {
    const mine = ++seq;
    try {
      const res = await fetch('/jump?q=' + encodeURIComponent(q.value), { cache: 'no-store' });
      if (!res.ok || mine !== seq) return;
      const d = await res.json();
      if (mine !== seq) return;
      results = d.results || [];
      render();
    } catch (e) { /* the box keeps what it had */ }
  }

  function open() {
    if (dlg.open) { q.select(); return; }
    opener = document.activeElement;
    q.value = '';
    results = [];
    render();
    dlg.showModal();
    q.focus();
    search();
  }

  function close() {
    if (dlg.open) dlg.close();
  }

  dlg.addEventListener('close', () => {
    if (opener && opener.isConnected && opener.focus) opener.focus({ preventScroll: true });
  });
  q.addEventListener('input', () => {
    clearTimeout(timer);
    timer = setTimeout(search, 60);
  });
  dlg.addEventListener('keydown', (e) => {
    // Home's and the chat's own keys stay out while the box is open.
    e.stopPropagation();
    const n = results.length;
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault();
        if (n) setActive((active + 1) % n);
        break;
      case 'ArrowUp':
        e.preventDefault();
        if (n) setActive((active - 1 + n) % n);
        break;
      case 'Enter':
        if (e.isComposing) return;
        e.preventDefault();
        if (active >= 0) go(results[active]);
        break;
      case 'Escape':
        e.preventDefault();
        close();
        break;
      case 'k': case 'K':
        if (e.metaKey || e.ctrlKey) { e.preventDefault(); close(); }
        break;
    }
  });
  // A click on the backdrop closes it.
  dlg.addEventListener('click', (e) => { if (e.target === dlg) close(); });

  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      open();
    }
  });
  document.addEventListener('click', (e) => {
    const b = e.target.closest('[data-jump]');
    if (!b) return;
    e.preventDefault();
    open();
  });
})();
