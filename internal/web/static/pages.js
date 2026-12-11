// Goals, runs and the off switch, wherever their buttons show: Today's
// Stop everything, a goal's page (Add a run, Park, Stop), a run's page
// (Message it, Stop it, Autopilot and You fly) and the archive's Reopen;
// and the buttons that post where they say (data-post): a track's level,
// Undo that, the evening note's Undo and Got it, a quiet row's Not needed.
// Each says what it did, with Undo when the answer names one (undo), and
// tells the page (ox:changed). A goal's, a run's, the Levels page and the
// archive redraw when Today's version moves, keeping folds open and
// leaving a box he's typing in alone.
(() => {
  'use strict';
  const tokenMeta = document.querySelector('meta[name="ox-token"]');
  const token = tokenMeta ? tokenMeta.content : '';
  const say = (text, undo) => { if (window.oxSay) window.oxSay(text, undo); };
  const changed = (ver) => document.dispatchEvent(new CustomEvent('ox:changed', { detail: ver || '' }));

  async function post(url, data) {
    const res = await fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
      body: JSON.stringify(data || {}),
      cache: 'no-store',
    });
    if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
    return res.json();
  }

  const enc = encodeURIComponent;
  function target(el) {
    if (el.dataset.post) return [el.dataset.post, el.dataset.level ? { level: el.dataset.level } : {}];
    if (el.dataset.engineDo) return ['/engine/' + enc(el.dataset.engineDo), { where: el.dataset.where || '' }];
    if (el.dataset.goalDo) return ['/goals/' + enc(el.dataset.goal) + '/' + enc(el.dataset.goalDo), {}];
    if (el.dataset.runDo) return ['/runs/' + enc(el.dataset.run) + '/' + enc(el.dataset.runDo), {}];
    return null;
  }

  document.addEventListener('click', async (e) => {
    const el = e.target.closest('[data-engine-do], [data-goal-do], [data-run-do], button[data-post]');
    if (!el) return;
    const t = target(el);
    if (!t) return;
    e.preventDefault();
    el.disabled = true;
    try {
      const r = await post(t[0], t[1]);
      say(r.said, r.undo ? async () => {
        try { const u = await post(r.undo, {}); say(u.said); changed(u.ver); } catch (x) { say("Couldn't undo: " + x.message); }
      } : null);
      if (r.url) { location.href = r.url; return; }
      const box = el.closest('details');
      if (box) box.open = false;
      changed(r.ver);
    } catch (err) {
      say(err.message);
    } finally {
      el.disabled = false;
    }
  });

  document.addEventListener('submit', async (e) => {
    const form = e.target.closest('form.pform');
    if (!form) return;
    e.preventDefault();
    const data = {};
    for (const f of form.elements) {
      if (!f.name) continue;
      data[f.name] = f.type === 'checkbox' ? f.checked : f.value;
    }
    const err = form.querySelector('.say-error');
    const btn = form.querySelector('button[type="submit"]');
    if (err) err.hidden = true;
    btn.disabled = true;
    try {
      const r = await post(form.dataset.post, data);
      say(r.said);
      form.reset();
      const box = form.closest('details');
      if (box) box.open = false;
      changed(r.ver);
    } catch (x) {
      if (err) { err.textContent = x.message; err.hidden = false; } else say(x.message);
    } finally {
      btn.disabled = false;
    }
  });

  // A link to a fold (a quick's "change": #move-track) opens it.
  const fold = location.hash && document.getElementById(location.hash.slice(1));
  if (fold && fold.tagName === 'DETAILS') fold.open = true;

  // A goal's or a run's page follows Today's version.
  const live = document.getElementById('live');
  if (!live) return;
  let loading = false;
  let want = '';
  const typing = () => {
    const a = document.activeElement;
    return (a && live.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName)) || live.querySelector('details.inline-form[open]');
  };
  async function reload() {
    if (loading) return;
    if (typing()) { setTimeout(reload, 3000); return; }
    loading = true;
    try {
      const res = await fetch(location.pathname, { cache: 'no-store' });
      if (!res.ok) return;
      const doc = new DOMParser().parseFromString(await res.text(), 'text/html');
      const next = doc.getElementById('live');
      if (!next) return;
      const open = new Set(Array.from(live.querySelectorAll('details[open][id]')).map((d) => d.id));
      live.innerHTML = next.innerHTML;
      live.dataset.v = next.dataset.v;
      for (const id of open) { const d = document.getElementById(id); if (d) d.open = true; }
    } catch (x) {
      /* the next version tries again */
    } finally {
      loading = false;
      if (want && want !== live.dataset.v) { want = ''; reload(); }
    }
  }
  document.addEventListener('ox:version', (e) => {
    if (e.detail && e.detail !== live.dataset.v) { want = e.detail; reload(); }
  });
  document.addEventListener('ox:changed', () => reload());
})();
