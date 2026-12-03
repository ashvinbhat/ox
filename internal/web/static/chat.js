// A Drover chat. The server streams the chat as blocks (his messages and
// Drover's turns) and swaps each in by id as it changes; this sends his
// messages and the buttons' actions, keeps open folds open, and follows
// the bottom while he's there.
(() => {
  'use strict';
  const body = document.body;
  const thread = document.getElementById('thread');
  const form = document.getElementById('say');
  const box = document.getElementById('say-box');
  const err = document.getElementById('say-error');
  const title = document.getElementById('chat-title');
  const token = document.querySelector('meta[name="ox-token"]').content;
  let chat = body.dataset.chat || '';
  let events = null;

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

  function connect() {
    if (!chat || !('EventSource' in window)) return;
    if (events) events.close();
    events = new EventSource('/chats/' + encodeURIComponent(chat) + '/events');
    events.addEventListener('block', (e) => {
      const d = JSON.parse(e.data);
      put(d.id, d.html);
    });
    events.addEventListener('state', (e) => {
      const d = JSON.parse(e.data);
      setState(d.state);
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
      if (!chat) {
        const res = await post('/chats', { text });
        chat = res.id;
        body.dataset.chat = chat;
        history.replaceState(null, '', res.url);
        connect();
      } else {
        await post('/chats/' + encodeURIComponent(chat) + '/send', { text });
      }
      box.value = '';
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
  box.addEventListener('input', autosize);

  document.addEventListener('click', async (e) => {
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
      if (action === 'allow' || action === 'deny') {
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
    if (e.key !== 'Escape') return;
    const typing = e.target.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (typing) {
      e.target.blur();
      return;
    }
    location.href = '/';
  });

  markEmpty();
  autosize();
  toBottom();
  connect();
  if (!busy()) box.focus({ preventScroll: true });
})();
