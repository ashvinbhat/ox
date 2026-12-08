// A Drover chat. The server streams the chat as blocks (his messages and
// Drover's turns) and swaps each in by id as it changes; this sends his
// messages and the buttons' actions, keeps open folds open, and follows
// the bottom while he's there. Today's version rides the same stream and
// goes on to the side list (rail.js) as an ox:version event. A thread's
// pinned card is answered with cards.js. What he's typed and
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
  // Every chat takes a message while it works: it reads it before its next
  // step, or After it's done holds it until the turn ends. While a card
  // waits, the message is his answer: the call doesn't run.
  const steers = body.dataset.steer === '1';
  // A desktop thread's page: its history streams with the chat that
  // continues it, and his first reply makes that chat.
  const threadID = body.dataset.thread || '';
  let chat = body.dataset.chat || '';
  let events = null;
  // New chat, on Drover's own chat and a track's.
  const fresh = document.querySelector('[data-action="fresh"]');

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
      if (d.id.startsWith('y') && fresh) fresh.hidden = false;
    });
    // The chat started fresh: the session before goes (it's in Archive),
    // and the new one's blocks follow.
    events.addEventListener('reset', () => {
      for (const el of Array.from(thread.children)) {
        if (/^[ytf][0-9]+$/.test(el.id)) el.remove();
      }
      if (fresh) fresh.hidden = true;
    });
    events.addEventListener('plan', (e) => {
      const d = JSON.parse(e.data);
      const old = document.getElementById('plan');
      const tpl = document.createElement('template');
      tpl.innerHTML = d.html.trim();
      if (old && tpl.content.firstElementChild) old.replaceWith(tpl.content.firstElementChild);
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
      if (steers) showHeld(d.queued || '');
      // A track's chat keeps its name: the track's, in the crumbs.
      if (d.title && !title.dataset.fixed) {
        title.textContent = d.title;
        document.title = d.title + ' · ox';
      }
    });
  }

  function autosize() {
    box.style.height = 'auto';
    box.style.height = Math.min(box.scrollHeight, window.innerHeight * 0.4) + 'px';
  }

  async function send(after) {
    const text = box.value.trim();
    if (!text || (busy() && !steers)) return;
    showError(null);
    try {
      if (threadID) {
        const res = await post('/thread/' + encodeURIComponent(threadID) + '/reply', { text, queue: body.dataset.busy === '1', after: !!after });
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
        const working = busy();
        await post('/chats/' + encodeURIComponent(chat) + '/send', { text, after: !!after });
        if (working && after) {
          showHeld(text);
          box.value = '';
          keepDraft();
          autosize();
          return;
        }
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
    send(false);
  });
  const afterBtn = form.querySelector('[data-after]');
  if (afterBtn) afterBtn.addEventListener('click', () => send(true));
  // Change the plan, from the plan's card: say what to change here.
  document.addEventListener('ox:plan', (e) => {
    if (!chat || e.detail.chat !== chat) return;
    e.preventDefault();
    if (!box.value.trim()) box.value = 'Change the plan: ';
    autosize();
    box.focus();
    box.setSelectionRange(box.value.length, box.value.length);
  });
  box.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      send(false);
    }
  });
  box.addEventListener('input', () => {
    autosize();
    keepDraft();
  });

  document.addEventListener('click', async (e) => {
    const u = e.target.closest('[data-action="unqueue"]');
    if (u && steers && chat) {
      const text = document.getElementById('held-text').textContent;
      try {
        await post('/chats/' + encodeURIComponent(chat) + '/unqueue');
        showHeld('');
        if (!box.value.trim()) box.value = text;
        autosize();
        box.focus();
      } catch (e2) {
        showError(e2);
      }
      return;
    }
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
    if (!b || !chat || b.closest('#pin')) return;
    const action = b.dataset.action;
    b.disabled = true;
    showError(null);
    try {
      if (action === 'allow' || action === 'always' || action === 'deny' || action === 'why') {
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
