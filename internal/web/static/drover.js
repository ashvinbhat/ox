// Home's ways into Drover: the box at the bottom starts a chat with what he
// typed, and Talk to Drover opens a chat about an ask. A chat row's Open
// chat is a plain link, so app.js's Enter runs it like any main action.
(() => {
  'use strict';
  const meta = document.querySelector('meta[name="ox-token"]');
  if (!meta || !document.getElementById('drover-box')) return;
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

})();
