// Home's ways into Drover: the box at the bottom starts a chat with what he
// typed, Talk to Drover opens a chat about an ask, and Enter on a chat row
// opens it.
(() => {
  'use strict';
  const meta = document.querySelector('meta[name="ox-token"]');
  if (!meta) return;
  const token = meta.content;
  const err = document.getElementById('drover-error');
  const form = document.getElementById('drover-box');
  const input = document.getElementById('drover-say');

  async function start(data) {
    err.hidden = true;
    try {
      const res = await fetch('/chats', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Ox-Token': token },
        body: JSON.stringify(data),
      });
      if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
      location.href = (await res.json()).url;
    } catch (e) {
      err.textContent = String(e.message || e);
      err.hidden = false;
    }
  }

  document.addEventListener('click', async (e) => {
    const b = e.target.closest('[data-talk]');
    if (!b) return;
    e.preventDefault();
    b.disabled = true;
    await start({ ask: b.dataset.talk });
    b.disabled = false;
  });

  form.addEventListener('submit', (e) => {
    e.preventDefault();
    const text = input.value.trim();
    if (!text) {
      input.focus();
      return;
    }
    start({ text });
  });

  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.metaKey || e.ctrlKey || e.altKey) return;
    const t = e.target;
    if (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName)) return;
    if (t.closest && t.closest('button, a, summary')) return;
    const el = document.querySelector('#home .nav.sel[data-chat]');
    if (!el) return;
    e.preventDefault();
    location.href = el.dataset.chat;
  });
})();
