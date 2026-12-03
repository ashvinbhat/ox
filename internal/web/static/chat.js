// A Drover chat. The server streams the chat as blocks (his messages and
// Drover's turns) and swaps each in by id as it changes; this sends his
// messages and the buttons' actions, keeps open folds open, and follows
// the bottom while he's there. Home's version rides the same stream and
// goes on to the rail (rail.js) as an ox:version event. What he's typed and
// not sent is kept per chat in this tab, so moving away and back loses
// nothing.
(() => {
  'use strict';
  const body = document.body;
  const thread = document.getElementById('thread');
  const form = document.getElementById('say');
  const box = document.getElementById('say-box');
  const err = document.getElementById('say-error');
  const title = document.getElementById('chat-title');
  const token = document.querySelector('meta[name="ox-token"]').content;
  const pin = document.getElementById('pin');
  const held = document.getElementById('held');
  // A desktop thread's page: its history streams with the chat that
  // continues it, and his first reply makes that chat.
  const threadID = body.dataset.thread || '';
  let chat = body.dataset.chat || '';
  let events = null;

  const draftKey = () => 'ox.draft.' + (threadID ? 'thread:' + threadID : chat || 'new');
  function keepDraft() {
    try {
      if (box.value.trim()) sessionStorage.setItem(draftKey(), box.value);
      else sessionStorage.removeItem(draftKey());
    } catch (e) { /* not kept */ }
  }
  function restoreDraft() {
    try {
      const kept = sessionStorage.getItem(draftKey());
      if (kept) box.value = kept;
    } catch (e) { /* nothing kept */ }
  }

  async function post(url, data) {
    const res = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
      body: JSON.stringify(data || {}),
    });
    if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
    return res.status === 204 ? null : res.json();
  }

  function showError(e) {
    err.textContent = e ? String(e.message || e) : '';
    err.hidden = !e;
  }

  const busy = () => body.dataset.state === 'working' || body.dataset.state === 'permit';
  const markEmpty = () => body.classList.toggle('empty', !thread.children.length);
  const nearBottom = () => window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 160;
  const toBottom = () => window.scrollTo(0, document.documentElement.scrollHeight);

  function put(id, html) {
    const stick = nearBottom();
    const tpl = document.createElement('template');
    tpl.innerHTML = html.trim();
    const el = tpl.content.firstElementChild;
    if (!el) return;
    const old = document.getElementById(id);
    if (old) {
      for (const d of old.querySelectorAll('details[open][data-key]')) {
        const same = el.querySelector('details[data-key="' + CSS.escape(d.dataset.key) + '"]');
        if (same) same.open = true;
      }
      for (const d of old.querySelectorAll('section.permit details[open]')) {
        const card = d.closest('section.permit');
        const same = card && el.querySelector('#' + CSS.escape(card.id) + ' details');
        if (same) same.open = true;
      }
      old.replaceWith(el);
    } else {
      thread.appendChild(el);
    }
    markEmpty();
    if (stick) toBottom();
  }

  function setState(state) {
    body.dataset.state = state;
  }

  function showHeld(text) {
    if (!held) return;
    held.hidden = !text;
    document.getElementById('held-text').textContent = text;
  }

  function hidePin() {
    if (pin) pin.hidden = true;
  }

  function connect() {
    if (!('EventSource' in window)) return;
    let url = '';
    if (threadID) url = '/thread/' + encodeURIComponent(threadID) + '/events' + (body.dataset.all ? '?all=1' : '');
    else if (chat) url = '/chats/' + encodeURIComponent(chat) + '/events';
    if (!url) return;
    if (events) events.close();
    events = new EventSource(url);
    document.dispatchEvent(new CustomEvent('ox:stream'));
    events.addEventListener('version', (e) => {
      document.dispatchEvent(new CustomEvent('ox:version', { detail: e.data }));
    });
    events.addEventListener('block', (e) => {
      const d = JSON.parse(e.data);
      put(d.id, d.html);
    });
    events.addEventListener('state', (e) => {
      const d = JSON.parse(e.data);
      setState(d.state);
      if (threadID) {
        body.dataset.busy = d.busy ? '1' : '';
        if (d.chat && d.chat !== chat) {
          chat = d.chat;
          body.dataset.chat = chat;
          hidePin();
        }
        showHeld(d.queued || '');
      }
      if (d.title) {
        title.textContent = d.title;
        document.title = d.title + ' · ox';
      }
    });
  }

  function autosize() {
    box.style.height = 'auto';
    box.style.height = Math.min(box.scrollHeight, window.innerHeight * 0.4) + 'px';
  }

  async function send() {
    const text = box.value.trim();
    if (!text || busy()) return;
    showError(null);
    try {
      if (threadID) {
        const res = await post('/thread/' + encodeURIComponent(threadID) + '/reply', { text, queue: body.dataset.busy === '1' });
        chat = res.chat;
        body.dataset.chat = chat;
        hidePin();
        box.value = '';
        keepDraft();
        autosize();
        if (res.queued) showHeld(text);
        else setState('working');
        toBottom();
        return;
      }
      if (!chat) {
        const res = await post('/chats', { text });
        box.value = '';
        keepDraft();
        chat = res.id;
        body.dataset.chat = chat;
        history.replaceState(null, '', res.url);
        connect();
      } else {
        await post('/chats/' + encodeURIComponent(chat) + '/send', { text });
      }
      box.value = '';
      keepDraft();
      autosize();
      setState('working');
      toBottom();
    } catch (e) {
      showError(e);
    }
  }

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    send();
  });
  box.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      send();
    }
  });
  box.addEventListener('input', () => {
    autosize();
    keepDraft();
  });

  // The pinned decision's own actions: snooze it, or drop it as not needed
  // with an optional reason, each with Undo.
  const undoOf = { snooze: 'unsnooze', drop: 'undrop' };
  const saidOf = { snooze: 'Snoozed for a day.', drop: 'Marked not needed.' };
  async function act(what, reason) {
    const res = await fetch('/act', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
      body: JSON.stringify({ id: pin.dataset.id, do: what, reason: reason || '' }),
      cache: 'no-store',
    });
    if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
  }
  async function pinAct(what, reason) {
    showError(null);
    try {
      await act(what, reason);
    } catch (e) {
      showError(e);
      return;
    }
    const was = pin.innerHTML;
    pin.textContent = '';
    const said = document.createElement('span');
    said.className = 'pin-hint';
    said.textContent = saidOf[what];
    const undo = document.createElement('button');
    undo.type = 'button';
    undo.className = 'btn soft sm';
    undo.textContent = 'Undo';
    undo.addEventListener('click', async () => {
      try {
        await act(undoOf[what], '');
        pin.innerHTML = was;
      } catch (e) {
        showError(e);
      }
    });
    const row = document.createElement('div');
    row.className = 'actions small';
    row.append(said, undo);
    pin.append(row);
  }
  function whyBox(btn) {
    if (pin.querySelector('.why')) return;
    const box2 = document.createElement('div');
    box2.className = 'why';
    const input = document.createElement('input');
    input.type = 'text';
    input.maxLength = 300;
    input.placeholder = 'Why not? (optional)';
    input.setAttribute('aria-label', 'Why is it not needed? (optional)');
    const go = document.createElement('button');
    go.type = 'button';
    go.className = 'btn act main';
    go.textContent = 'Drop it';
    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'btn act';
    cancel.textContent = 'Cancel';
    const submit = () => { const r = input.value; box2.remove(); pinAct(btn.dataset.pin, r); };
    go.addEventListener('click', submit);
    cancel.addEventListener('click', () => { box2.remove(); btn.focus(); });
    input.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); submit(); }
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); box2.remove(); btn.focus(); }
    });
    box2.append(input, go, cancel);
    btn.closest('.actions').after(box2);
    input.focus();
  }

  document.addEventListener('click', async (e) => {
    const p = e.target.closest('[data-pin]');
    if (p && pin) {
      if (p.hasAttribute('data-why')) whyBox(p);
      else pinAct(p.dataset.pin, '');
      return;
    }
    const u = e.target.closest('[data-action="unqueue"]');
    if (u && threadID) {
      const text = document.getElementById('held-text').textContent;
      try {
        await post('/thread/' + encodeURIComponent(threadID) + '/unqueue');
        showHeld('');
        if (!box.value.trim()) box.value = text;
        autosize();
        box.focus();
      } catch (e2) {
        showError(e2);
      }
      return;
    }
    const b = e.target.closest('[data-action]');
    if (b && b.dataset.action === 'open-settings') {
      b.disabled = true;
      showError(null);
      try {
        await post('/drover/settings/open');
      } catch (e2) {
        showError(e2);
      } finally {
        b.disabled = false;
      }
      return;
    }
    if (!b || !chat) return;
    const action = b.dataset.action;
    b.disabled = true;
    showError(null);
    try {
      if (action === 'allow' || action === 'deny' || action === 'why') {
        await post('/chats/' + encodeURIComponent(chat) + '/permits/' + encodeURIComponent(b.dataset.card), { decision: action });
      } else {
        await post('/chats/' + encodeURIComponent(chat) + '/' + action);
      }
      if (action === 'close') location.href = '/';
    } catch (e2) {
      showError(e2);
    } finally {
      b.disabled = false;
    }
  });

  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape' || e.defaultPrevented) return;
    const typing = e.target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (typing) {
      e.target.blur();
      return;
    }
    location.href = '/';
  });

  restoreDraft();
  markEmpty();
  autosize();
  toBottom();
  connect();
  if (!busy()) box.focus({ preventScroll: true });
})();
