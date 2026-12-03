// The rail beside a chat. ⌘\ or « hides it, and this browser remembers;
// on a phone it's a drawer behind the ox mark. It follows home: the page's
// own stream says when home's version moves (an ox:version event from
// chat.js), and this swaps the lists in.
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
    const t = e.target.closest('.rail [data-talk]');
    if (t && window.oxTalk) {
      e.preventDefault();
      t.disabled = true;
      window.oxTalk(t.dataset.talk).catch((err) => {
        t.disabled = false;
        t.title = "Couldn't open a chat: " + err.message;
      });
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
        const res = await fetch('/rail?here=' + encodeURIComponent(location.pathname), { cache: 'no-store' });
        if (!res.ok) break;
        const html = await res.text();
        const focused = rail.contains(document.activeElement) && lists.contains(document.activeElement)
          ? document.activeElement.getAttribute('href') || document.activeElement.dataset.talk : null;
        lists.innerHTML = html;
        lists.dataset.v = res.headers.get('X-Ox-Version') || asked;
        if (focused) {
          const again = Array.from(lists.querySelectorAll('.rl')).find((el) => (el.getAttribute('href') || el.dataset.talk) === focused);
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
