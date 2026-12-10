// Cards, wherever they show: Today, the Drover dock, a thread's page. A
// button answers the card (the first answer wins; one given elsewhere
// first says where), Edit changes a Send's exact text, Not now snoozes it,
// Dismiss puts it away until its source moves (✓ with Undo), a Do card's
// Open opens the app its step is done in, and ⋯
// holds "Didn't need to ask me", Snooze, Dismiss and Ask Drover. Undo on a
// Drover ✓ line puts back what it did; Change the plan goes to the chat's
// box. A card counting down shows the minutes left, with Stop. The
// morning card's top goals reorder (Reorder: Move up) or swap with one
// not picked (Swap one: Swap this, then Put this in); Friday's ticks pick
// which parked goals close. Each change
// says what it did, with Undo where there is one, and tells the page
// (ox:changed) so it redraws.
(() => {
  'use strict';
  const tokenMeta = document.querySelector('meta[name="ox-token"]');
  const token = tokenMeta ? tokenMeta.content : '';
  const toast = document.getElementById('toast');

  let toastTimer = 0;
  function say(text, undo) {
    if (!toast) return;
    toast.querySelector('.toast-text').textContent = text;
    const btn = toast.querySelector('.toast-undo');
    btn.hidden = !undo;
    btn.onclick = undo ? () => { toast.hidden = true; undo(); } : null;
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { toast.hidden = true; }, undo ? 8000 : 5000);
  }
  window.oxSay = say;

  async function post(url, data) {
    const res = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
      body: JSON.stringify(data || {}),
      cache: 'no-store',
    });
    if (!res.ok) {
      const err = new Error((await res.text()).trim() || res.statusText);
      err.status = res.status;
      throw err;
    }
    return res.status === 204 ? {} : res.json();
  }

  const changed = (ver) => document.dispatchEvent(new CustomEvent('ox:changed', { detail: ver || '' }));
  const cardOf = (el) => {
    const c = el.closest('[data-card]');
    return c ? c.dataset.card : '';
  };
  const fullOf = (el) => el.closest('.cfull');
  const url = (id, what) => '/cards/' + encodeURIComponent(id) + '/' + what;

  // done says what happened on a card that stays on screen until the page
  // redraws: a thread's pinned card, which no redraw replaces.
  function done(el, text, undo) {
    const pin = el.closest('#pin');
    if (!pin) return;
    const note = document.createElement('p');
    note.className = 'pin-hint';
    note.textContent = text;
    if (undo) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'btn soft sm';
      b.textContent = 'Undo';
      b.onclick = () => { b.disabled = true; undo(); };
      note.append(' ', b);
    }
    const f = pin.querySelector('.cfull');
    if (f) f.replaceWith(note);
  }

  async function answer(btn, answerText) {
    const f = fullOf(btn);
    const id = btn.dataset.card || (f && f.dataset.card);
    if (!id) return;
    const hash = btn.dataset.hash !== undefined ? btn.dataset.hash : (f ? f.dataset.hash : '');
    const where = btn.dataset.where || (f ? f.dataset.where : 'today');
    btn.disabled = true;
    try {
      const r = await post(url(id, 'answer'), { answer: answerText, hash, where });
      say(r.said);
      done(btn, r.said);
      changed(r.ver);
    } catch (e) {
      say(e.message);
      if (e.status === 409) changed();
    } finally {
      btn.disabled = false;
    }
  }

  async function act(el, what) {
    const id = cardOf(el);
    if (!id) return;
    const menu = el.closest('details.more');
    if (menu) menu.open = false;
    try {
      let r;
      switch (what) {
        case 'snooze':
          r = await post(url(id, 'snooze'));
          say(r.said, async () => {
            try { changed((await post(url(id, 'unsnooze'))).ver); say('Back on Today.'); } catch (e) { say("Couldn't undo: " + e.message); }
          });
          done(el, r.said);
          break;
        case 'dismiss': {
          // A ✓ line with Undo: the card opens again where it was.
          const inPin = !!el.closest('#pin');
          r = await post(url(id, 'dismiss'));
          const back = async () => {
            try {
              changed((await post(url(id, 'undismiss'))).ver);
              say('Back on Today.');
              if (inPin) location.reload(); // no redraw puts a pinned card back
            } catch (e) { say("Couldn't undo: " + e.message); }
          };
          say('✓ ' + r.said, back);
          done(el, '✓ ' + r.said, back);
          break;
        }
        case 'unneeded':
        case 'needed':
          r = await post(url(id, 'unneeded'), { on: what === 'unneeded' });
          say(r.said, what === 'unneeded' ? async () => {
            try { changed((await post(url(id, 'unneeded'), { on: false })).ver); say('Taken back.'); } catch (e) { say("Couldn't undo: " + e.message); }
          } : null);
          break;
        case 'stop':
          r = await post(url(id, 'stop'));
          say(r.said);
          break;
        case 'open':
          // A Do card's app opens on his Mac; Done answers once he's done it.
          r = await post(url(id, 'open'));
          say(r.said);
          break;
        case 'ask':
          document.dispatchEvent(new CustomEvent('ox:ask', { detail: { card: id, question: el.dataset.question || '' } }));
          return;
        case 'edit':
          editBox(el);
          return;
        case 'brief':
          briefBox(el);
          return;
        case 'plan': {
          // The chat that showed the plan takes the change in its box: the
          // dock or the chat's page handles it, else its page opens.
          const chat = el.dataset.chat || '';
          const ev = new CustomEvent('ox:plan', { detail: { chat }, cancelable: true });
          if (document.dispatchEvent(ev)) location.href = '/chats/' + encodeURIComponent(chat);
          return;
        }
        default:
          return;
      }
      changed(r.ver);
    } catch (e) {
      say(e.message);
      if (e.status === 409) changed();
    }
  }

  // editBox turns a Send's exact text into a box: Save changes it, and
  // the card asks again with the new text.
  function editBox(btn) {
    const f = fullOf(btn);
    if (!f || f.querySelector('.edit-box')) return;
    const quote = f.querySelector('.exact');
    const box = document.createElement('div');
    box.className = 'edit-box';
    const ta = document.createElement('textarea');
    ta.value = quote ? quote.textContent : '';
    ta.rows = 5;
    ta.setAttribute('aria-label', 'The exact text');
    const row = document.createElement('div');
    row.className = 'actions';
    const save = document.createElement('button');
    save.type = 'button';
    save.className = 'btn primary sm';
    save.textContent = 'Save the text';
    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'btn soft sm';
    cancel.textContent = 'Cancel';
    row.append(save, cancel);
    box.append(ta, row);
    if (quote) {
      quote.hidden = true;
      quote.after(box);
    } else {
      f.prepend(box);
    }
    f.classList.add('editing');
    ta.focus();
    const close = () => { box.remove(); if (quote) quote.hidden = false; f.classList.remove('editing'); };
    cancel.addEventListener('click', close);
    save.addEventListener('click', async () => {
      save.disabled = true;
      try {
        const r = await post(url(f.dataset.card, 'edit'), { text: ta.value });
        say(r.said);
        if (!document.getElementById('today')) { location.reload(); return; }
        close();
        changed(r.ver);
      } catch (e) {
        say(e.message);
        save.disabled = false;
      }
    });
  }

  // briefBox turns a goal's Start card's brief into a box: Save changes
  // the brief before his Go, and the card shows the new one.
  function briefBox(btn) {
    const f = fullOf(btn);
    if (!f || f.querySelector('.edit-box')) return;
    const shown = f.querySelector('.brief');
    const box = document.createElement('div');
    box.className = 'edit-box';
    const ta = document.createElement('textarea');
    const text = f.querySelector('.brief-text');
    ta.value = text ? text.textContent : '';
    ta.rows = 8;
    ta.setAttribute('aria-label', 'The brief');
    const row = document.createElement('div');
    row.className = 'actions';
    const save = document.createElement('button');
    save.type = 'button';
    save.className = 'btn primary sm';
    save.textContent = 'Save the brief';
    const cancel = document.createElement('button');
    cancel.type = 'button';
    cancel.className = 'btn soft sm';
    cancel.textContent = 'Cancel';
    row.append(save, cancel);
    box.append(ta, row);
    if (shown) {
      shown.hidden = true;
      shown.after(box);
    } else {
      f.prepend(box);
    }
    f.classList.add('editing');
    ta.focus();
    const close = () => { box.remove(); if (shown) shown.hidden = false; f.classList.remove('editing'); };
    cancel.addEventListener('click', close);
    save.addEventListener('click', async () => {
      save.disabled = true;
      try {
        const r = await post('/goals/' + encodeURIComponent(btn.dataset.goal) + '/brief', { brief: ta.value });
        say(r.said);
        if (text) text.textContent = ta.value.trim();
        close();
        changed(r.ver);
      } catch (e) {
        say(e.message);
        save.disabled = false;
      }
    });
  }

  // A day card's list: the morning's order and swap, Friday's ticks. The
  // card keeps what he picked; Go answers with it.
  const refsOf = (list) => Array.from(list.querySelectorAll(':scope > li[data-ref]')).map((li) => li.dataset.ref);
  async function setItems(f, refs) {
    try {
      const r = await post(url(f.dataset.card, 'items'), { refs });
      say(r.said);
      changed(r.ver);
    } catch (e) {
      say(e.message);
      changed();
    }
  }
  function itemsMode(btn) {
    const f = fullOf(btn);
    if (!f) return;
    const mode = f.dataset.mode === btn.dataset.itemsMode ? '' : btn.dataset.itemsMode;
    f.dataset.mode = mode;
    for (const b of f.querySelectorAll('[data-items-mode]')) b.setAttribute('aria-pressed', String(b.dataset.itemsMode === mode));
    const list = f.querySelector('ol[data-items]');
    if (!list) return;
    list.querySelectorAll(':scope > li').forEach((li, i) => {
      li.classList.remove('swap-out');
      li.querySelector('.item-up').hidden = mode !== 'reorder' || i === 0;
      li.querySelector('.item-out').hidden = mode !== 'swap';
    });
    for (const b of f.querySelectorAll('.item-in')) b.hidden = true;
    const fold = f.querySelector('.ditems-fold');
    if (fold && mode === 'swap') fold.open = true;
  }
  function itemDo(btn) {
    const f = fullOf(btn);
    const list = f && f.querySelector('ol[data-items]');
    if (!list) return;
    const li = btn.closest('li');
    const refs = refsOf(list);
    switch (btn.dataset.itemDo) {
      case 'up': {
        const i = refs.indexOf(li.dataset.ref);
        if (i <= 0) return;
        [refs[i - 1], refs[i]] = [refs[i], refs[i - 1]];
        setItems(f, refs);
        return;
      }
      case 'out':
        list.querySelectorAll(':scope > li').forEach((x) => x.classList.toggle('swap-out', x === li));
        for (const b of f.querySelectorAll('.item-in')) b.hidden = false;
        say('Now pick the goal to put in its place.');
        return;
      case 'in': {
        const out = list.querySelector(':scope > li.swap-out');
        if (!out) { say('Pick the one to swap out first.'); return; }
        setItems(f, refs.map((r) => (r === out.dataset.ref ? li.dataset.ref : r)));
        return;
      }
    }
  }
  document.addEventListener('change', (e) => {
    const box = e.target.closest('[data-item-check]');
    if (!box) return;
    const f = fullOf(box);
    if (!f) return;
    const refs = Array.from(f.querySelectorAll('[data-item-check]:checked')).map((x) => x.value);
    setItems(f, refs);
  });

  // The countdown on a card that goes unless he stops it, from the time
  // left when ox drew it. When it's up, the page asks for a redraw: ox
  // answers it on its next tick.
  function tick() {
    for (const el of document.querySelectorAll('[data-goes]')) {
      if (!el.dataset.t0) el.dataset.t0 = String(Date.now());
      const left = Number(el.dataset.goes) - (Date.now() - Number(el.dataset.t0));
      const out = el.querySelector('.goes-left');
      if (!out) continue;
      if (left <= 0) {
        out.textContent = 'a moment';
        if (!el.dataset.asked) { el.dataset.asked = '1'; setTimeout(() => changed(), 6000); }
        continue;
      }
      const m = Math.floor(left / 60000);
      const s = Math.floor((left % 60000) / 1000);
      out.textContent = m + ':' + String(s).padStart(2, '0');
    }
  }
  tick();
  setInterval(tick, 1000);

  // Undo on a ✓ line Drover's tools left in a chat.
  async function undo(btn) {
    btn.disabled = true;
    try {
      const r = await post('/drover/acts/' + encodeURIComponent(btn.dataset.undo) + '/undo');
      say(r.said);
      changed(r.ver);
    } catch (e) {
      say(e.message);
    } finally {
      btn.disabled = false;
    }
  }

  document.addEventListener('click', (e) => {
    const u = e.target.closest('[data-undo]');
    if (u) {
      e.preventDefault();
      undo(u);
      return;
    }
    const a = e.target.closest('[data-answer]');
    if (a) {
      e.preventDefault();
      answer(a, a.dataset.answer);
      return;
    }
    const m = e.target.closest('[data-items-mode]');
    if (m) {
      e.preventDefault();
      itemsMode(m);
      return;
    }
    const it = e.target.closest('[data-item-do]');
    if (it) {
      e.preventDefault();
      itemDo(it);
      return;
    }
    const d = e.target.closest('[data-card-do]');
    if (d) {
      e.preventDefault();
      act(d, d.dataset.cardDo);
      return;
    }
    // A click outside an open ⋯ closes it.
    for (const m of document.querySelectorAll('details.more[open]')) {
      if (!m.contains(e.target)) m.open = false;
    }
  });

  document.addEventListener('submit', (e) => {
    const form = e.target.closest('.cfree');
    if (!form) return;
    e.preventDefault();
    const input = form.querySelector('input');
    const text = input.value.trim();
    if (!text) { input.focus(); return; }
    answer(form.querySelector('button[type="submit"]'), text);
  });

  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    const open = document.querySelector('details.more[open]');
    if (open) {
      e.preventDefault();
      e.stopImmediatePropagation();
      open.open = false;
      open.querySelector('summary').focus();
    }
  }, true);
})();
