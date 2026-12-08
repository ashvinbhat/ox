// The Drover dock beside Today: the one Drover chat, every track's. It
// streams the chat's turns (blocks swapped in by id, as on a chat's page),
// sends what he writes, answers Drover's permission cards, and stops a
// turn. "Ask Drover" on a card puts that card above the box, so the next
// message carries it, and a track filtered on Today goes with every
// message. Today's Start box sends through the same say, with its track.
// The chat's stream also carries Today's version, which goes on to the
// page as ox:version.
(() => {
  'use strict';
  const dock = document.getElementById('dock');
  if (!dock) return;
  const token = document.querySelector('meta[name="ox-token"]').content;
  const thread = document.getElementById('dock-thread');
  const form = document.getElementById('dock-say');
  const box = document.getElementById('dock-box');
  const err = document.getElementById('dock-error');
  const hello = document.getElementById('dock-hello');
  const about = document.getElementById('dock-about');
  const aboutText = document.getElementById('dock-about-text');
  const stop = document.getElementById('dock-stop');
  const after = document.getElementById('dock-after');
  const held = document.getElementById('dock-held');
  const heldText = document.getElementById('dock-held-text');
  const keep = 12; // turns kept in the dock; the full chat has the rest
  let chat = dock.dataset.chat || '';
  let card = '';
  let events = null;
  let fresh = false; // a new stream sends every block again, from the first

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

  const busy = () => dock.dataset.state === 'working' || dock.dataset.state === 'permit';
  const toBottom = () => { thread.scrollTop = thread.scrollHeight; };

  function put(id, html) {
    const stick = thread.scrollTop + thread.clientHeight >= thread.scrollHeight - 80;
    const tpl = document.createElement('template');
    tpl.innerHTML = html.trim();
    const el = tpl.content.firstElementChild;
    if (!el) return;
    const old = document.getElementById(id);
    if (old && thread.contains(old)) {
      for (const d of old.querySelectorAll('details[open][data-key]')) {
        const same = el.querySelector('details[data-key="' + CSS.escape(d.dataset.key) + '"]');
        if (same) same.open = true;
      }
      old.replaceWith(el);
    } else {
      thread.appendChild(el);
      while (thread.children.length > keep) thread.firstElementChild.remove();
    }
    hello.hidden = true;
    if (stick) toBottom();
  }

  function connect() {
    if (!chat || !('EventSource' in window)) return;
    if (events) events.close();
    events = new EventSource('/chats/' + encodeURIComponent(chat) + '/events');
    events.addEventListener('open', () => { fresh = true; });
    document.dispatchEvent(new CustomEvent('ox:stream'));
    events.addEventListener('version', (e) => {
      document.dispatchEvent(new CustomEvent('ox:version', { detail: e.data }));
    });
    events.addEventListener('block', (e) => {
      const d = JSON.parse(e.data);
      if (fresh) {
        fresh = false;
        thread.textContent = '';
      }
      put(d.id, d.html);
    });
    events.addEventListener('state', (e) => {
      const d = JSON.parse(e.data);
      dock.dataset.state = d.state;
      showHeld(d.queued || '');
    });
    events.addEventListener('plan', (e) => {
      const d = JSON.parse(e.data);
      const old = document.getElementById('dock-plan');
      const tpl = document.createElement('template');
      tpl.innerHTML = d.html.replace('id="plan"', 'id="dock-plan"').trim();
      if (old && tpl.content.firstElementChild) old.replaceWith(tpl.content.firstElementChild);
    });
  }

  function setAbout(id, question) {
    card = id;
    aboutText.textContent = question;
    about.hidden = !id;
  }

  function autosize() {
    box.style.height = 'auto';
    box.style.height = Math.min(box.scrollHeight, 200) + 'px';
  }

  function showHeld(text) {
    held.hidden = !text;
    heldText.textContent = text;
  }

  // The track filtered on Today, "" for all of it.
  const filtered = () => {
    const stack = document.querySelector('#today .stack');
    return stack ? stack.dataset.track || '' : '';
  };

  // say is the one way his words reach Drover from this page: the dock's
  // box and the Start box. The server picks the chat that hears them.
  async function say(text, opts) {
    const working = busy();
    const r = await post('/drover/say', Object.assign({ text, track: filtered() }, opts));
    if (working && opts.after) showHeld(text);
    else dock.dataset.state = 'working';
    if (r.chat !== chat) {
      chat = r.chat;
      dock.dataset.chat = chat;
      connect();
    }
  }

  // While Drover works, a message goes in before its next step, or with
  // After it's done once the turn ends.
  async function send(later) {
    const text = box.value.trim();
    if (!text) { box.focus(); return; }
    showError(null);
    try {
      await say(text, { card, after: !!later });
      box.value = '';
      autosize();
      setAbout('', '');
    } catch (e) {
      showError(e);
    }
  }

  // Today's Start box: Enter hands the line to Drover with the track
  // filtered, or the one he picked. Its answer shows here, and the plan or
  // goal's Start card on Today under that track.
  async function start(form) {
    const input = form.querySelector('#start-box');
    const pick = form.querySelector('#start-track');
    const fail = document.getElementById('start-error');
    const text = input.value.trim();
    if (!text) { input.focus(); return; }
    if (fail) fail.hidden = true;
    input.readOnly = true;
    try {
      await say(text, { track: pick ? pick.value : form.dataset.track || '', start: true });
      input.value = '';
      if (pick) pick.value = '';
      if (window.oxSay) window.oxSay('Sent to Drover. Nothing runs before your Go.');
    } catch (e) {
      if (fail) { fail.textContent = String(e.message || e); fail.hidden = false; }
    } finally {
      input.readOnly = false;
    }
  }
  document.addEventListener('submit', (e) => {
    const form = e.target.closest('#start');
    if (!form) return;
    e.preventDefault();
    start(form);
  });
  document.addEventListener('keydown', (e) => {
    if (e.target.id !== 'start-box' || e.key !== 'Enter' || e.isComposing) return;
    e.preventDefault();
    start(e.target.form);
  });

  form.addEventListener('submit', (e) => { e.preventDefault(); send(false); });
  after.addEventListener('click', () => send(true));
  box.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); send(false); }
  });
  document.getElementById('dock-unqueue').addEventListener('click', async () => {
    if (!chat) return;
    const text = heldText.textContent;
    try {
      await post('/chats/' + encodeURIComponent(chat) + '/unqueue');
      showHeld('');
      if (!box.value.trim()) box.value = text;
      autosize();
      box.focus();
    } catch (e) {
      showError(e);
    }
  });
  // Change the plan, from the plan's card: say what to change here.
  document.addEventListener('ox:plan', (e) => {
    if (!chat || e.detail.chat !== chat) return;
    e.preventDefault();
    if (!box.value.trim()) box.value = 'Change the plan: ';
    autosize();
    box.focus();
  });
  box.addEventListener('input', autosize);
  document.getElementById('dock-about-x').addEventListener('click', () => { setAbout('', ''); box.focus(); });

  stop.addEventListener('click', async () => {
    if (!chat) return;
    stop.disabled = true;
    try { await post('/chats/' + encodeURIComponent(chat) + '/stop'); } catch (e) { showError(e); } finally { stop.disabled = false; }
  });

  // Drover's own buttons in its turns: a permission card, Try again,
  // Continue, opening its settings.
  thread.addEventListener('click', async (e) => {
    const b = e.target.closest('[data-action]');
    if (!b || !chat) return;
    const a = b.dataset.action;
    b.disabled = true;
    showError(null);
    try {
      if (a === 'allow' || a === 'always' || a === 'deny' || a === 'why') {
        await post('/chats/' + encodeURIComponent(chat) + '/permits/' + encodeURIComponent(b.dataset.card), { decision: a });
      } else if (a === 'open-settings') {
        await post('/drover/settings/open');
      } else if (a === 'retry' || a === 'continue') {
        await post('/chats/' + encodeURIComponent(chat) + '/' + a);
      }
    } catch (e2) {
      showError(e2);
    } finally {
      b.disabled = false;
    }
  });

  // Ask Drover, from any card's ⋯.
  document.addEventListener('ox:ask', (e) => {
    setAbout(e.detail.card, e.detail.question);
    dock.scrollIntoView({ block: 'nearest' });
    box.focus();
  });

  toBottom();
  connect();
})();
