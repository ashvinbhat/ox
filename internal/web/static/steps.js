// steps.js opens a step: the first time its fold opens, it loads the step
// from the fold's data-step and puts it inside. A fold a redraw reopens
// loads again, from what the page already has once the step's result is
// in. Copy copies a step's raw lines.
(() => {
  const loaded = new Map(); // a step's URL → its HTML, once its result is in

  function failed(body, d, e) {
    body.textContent = '';
    const p = document.createElement('p');
    p.className = 'say-error';
    p.textContent = "Couldn't open this step: " + (e && e.message ? e.message : e);
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'btn soft sm';
    b.dataset.stepRetry = '';
    b.textContent = 'Try again';
    body.append(p, b);
  }

  async function load(d) {
    const body = d.querySelector(':scope > .step-body');
    if (!body || body.dataset.state === 'loading' || body.dataset.state === 'done') return;
    const url = d.dataset.step;
    if (loaded.has(url)) {
      body.innerHTML = loaded.get(url);
      body.dataset.state = 'done';
      return;
    }
    body.dataset.state = 'loading';
    body.innerHTML = '<p class="sub step-loading">Opening…</p>';
    try {
      const r = await fetch(url, { headers: { Accept: 'text/html' }, credentials: 'same-origin' });
      const html = await r.text();
      if (!r.ok) throw new Error(html.trim() || 'ox answered ' + r.status);
      body.innerHTML = html;
      body.dataset.state = 'done';
      if (body.querySelector('[data-final]')) loaded.set(url, html);
    } catch (e) {
      body.dataset.state = '';
      failed(body, d, e);
    }
  }

  document.addEventListener('toggle', (e) => {
    const d = e.target;
    if (d instanceof HTMLDetailsElement && d.open && d.dataset.step) load(d);
  }, true);

  document.addEventListener('click', async (e) => {
    const retry = e.target.closest('[data-step-retry]');
    if (retry) {
      const d = retry.closest('details[data-step]');
      if (d) load(d);
      return;
    }
    const copy = e.target.closest('[data-copy]');
    if (!copy) return;
    const raw = copy.closest('.step-raw');
    if (!raw) return;
    const text = Array.from(raw.querySelectorAll('pre')).map((p) => p.textContent).join('\n');
    try {
      await navigator.clipboard.writeText(text);
      copy.textContent = 'Copied';
    } catch {
      copy.textContent = "Couldn't copy";
    }
    setTimeout(() => { copy.textContent = 'Copy'; }, 1500);
  });

  // A step already open when the page loads (a redraw kept it open).
  for (const d of document.querySelectorAll('details[open][data-step]')) load(d);
})();
