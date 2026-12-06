// The side list beside every page: Today and the tracks. ⌘\ or « hides
// it, and this browser remembers; on a phone it's a drawer behind the ox
// mark. It follows Today: the page's own stream says when Today's version
// moves (an ox:version event from chat.js or dock.js; a page with no stream
// of its own gets one here), and this swaps the lines in. + New track opens
// a small form that adds a track to tracks.yaml.
(() => {
  'use strict';
  const rail = document.getElementById('rail');
  if (!rail) return;
  const root = document.documentElement;
  const body = document.body;
  const lists = document.getElementById('rail-lists');
  const scrim = document.querySelector('.scrim');
  const showBtn = document.querySelector('.rail-show');
  const narrow = window.matchMedia('(max-width: 860px)');
  const save = (v) => { try { localStorage.setItem('ox.rail', v); } catch (e) { /* not remembered */ } };
  const drawerOpen = () => body.classList.contains('drawer-open');

  function setDrawer(open) {
    body.classList.toggle('drawer-open', open);
    scrim.hidden = !open;
    showBtn.setAttribute('aria-expanded', String(open));
    if (open) {
      const here = rail.querySelector('[aria-current="page"]') || rail.querySelector('a, button');
      if (here) here.focus({ preventScroll: true });
    } else if (rail.contains(document.activeElement)) {
      showBtn.focus();
    }
  }

  function setHidden(off) {
    root.classList.toggle('rail-off', off);
    save(off ? 'hidden' : 'shown');
    showBtn.setAttribute('aria-expanded', String(!off));
    if (off) showBtn.focus();
    else rail.querySelector('.rail-hide').focus();
  }

  // want is "show", "hide", or undefined to flip it.
  function toggle(want) {
    if (narrow.matches) {
      setDrawer(want === undefined ? !drawerOpen() : want === 'show');
      return;
    }
    setHidden(want === undefined ? !root.classList.contains('rail-off') : want === 'hide');
  }

  function sync() {
    showBtn.setAttribute('aria-expanded', String(narrow.matches ? drawerOpen() : !root.classList.contains('rail-off')));
  }

  document.addEventListener('click', (e) => {
    const b = e.target.closest('[data-rail]');
    if (b) {
      toggle(b.dataset.rail === 'close' ? 'hide' : b.dataset.rail);
      return;
    }
    if (e.target.closest('[data-newtrack="cancel"]')) {
      const nt = document.getElementById('newtrack');
      nt.open = false;
      nt.querySelector('summary').focus();
    }
  });

  // Capture, so the chat's own Esc (back home) waits for the drawer.
  document.addEventListener('keydown', (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === '\\') {
      e.preventDefault();
      toggle();
      return;
    }
    if (e.key === 'Escape' && narrow.matches && drawerOpen() && !document.querySelector('dialog[open]')) {
      e.preventDefault();
      e.stopImmediatePropagation();
      setDrawer(false);
    }
  }, true);
  narrow.addEventListener('change', () => { body.classList.remove('drawer-open'); scrim.hidden = true; sync(); });
  sync();

  // Live lists. Only the latest version matters; one fetch at a time.
  let want = '';
  let loading = false;
  async function refresh() {
    if (loading) return;
    loading = true;
    try {
      while (want && want !== lists.dataset.v) {
        const asked = want;
        const res = await fetch('/side?here=' + encodeURIComponent(location.pathname + location.search), { cache: 'no-store' });
        if (!res.ok) break;
        const html = await res.text();
        const focused = lists.contains(document.activeElement) ? document.activeElement.getAttribute('href') : null;
        lists.innerHTML = html;
        lists.dataset.v = res.headers.get('X-Ox-Version') || asked;
        if (focused) {
          const again = Array.from(lists.querySelectorAll('.rl')).find((el) => el.getAttribute('href') === focused);
          if (again) again.focus({ preventScroll: true });
        }
        if (lists.dataset.v !== want && asked === want) break; // the server is behind; the next event catches up
      }
    } catch (e) {
      /* the next version tries again */
    } finally {
      loading = false;
    }
  }
  document.addEventListener('ox:version', (e) => {
    want = e.detail;
    refresh();
  });
  document.addEventListener('ox:changed', (e) => {
    if (e.detail) {
      want = e.detail;
      refresh();
    }
  });

  // + New track: name, the words that put a thread in it, a goal.
  const ntForm = document.getElementById('newtrack-form');
  if (ntForm) {
    const ntErr = document.getElementById('nt-error');
    const nt = document.getElementById('newtrack');
    nt.addEventListener('toggle', () => { if (nt.open) document.getElementById('nt-name').focus(); });
    ntForm.addEventListener('submit', async (e) => {
      e.preventDefault();
      ntErr.hidden = true;
      const btn = ntForm.querySelector('button[type="submit"]');
      btn.disabled = true;
      try {
        const meta = document.querySelector('meta[name="ox-token"]');
        const res = await fetch('/tracks', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json', 'X-Ox-Token': meta ? meta.content : '' },
          body: JSON.stringify({
            name: ntForm.elements.name.value,
            terms: ntForm.elements.terms.value,
            goal: ntForm.elements.goal.value,
          }),
        });
        if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
        location.href = (await res.json()).url;
      } catch (err) {
        ntErr.textContent = err.message;
        ntErr.hidden = false;
        btn.disabled = false;
      }
    });
  }

  // A page with no stream of its own yet (a new chat) follows home's.
  let own = null;
  if (!body.dataset.chat && !body.dataset.thread && 'EventSource' in window) {
    own = new EventSource('/events');
    own.addEventListener('version', (e) => document.dispatchEvent(new CustomEvent('ox:version', { detail: e.data })));
  }
  document.addEventListener('ox:stream', () => {
    if (own) { own.close(); own = null; }
  });
})();
