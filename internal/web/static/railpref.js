// Before the page draws: keep the rail hidden if he hid it last time, so it
// never flashes in and out.
try {
  if (localStorage.getItem('ox.rail') === 'hidden') document.documentElement.classList.add('rail-off');
} catch (e) { /* storage blocked: the rail shows */ }
