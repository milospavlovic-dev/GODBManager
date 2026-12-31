import { h } from '../core/dom.js';

const least = 60; // neither side gets smaller, so that both can be found again

// fit keeps a height so that both sides stay in view.
export const fit = (height, both) => Math.round(Math.max(least, Math.min(height, both - least)));

// splitter is the bar between two panes, one above the other: drag it, or
// use the arrow keys. pane gets the height, other takes the rest; above says
// that pane is the upper one. With key the height is remembered.
export function splitter({ pane, other, above = false, key = '', label }) {
  const bar = h('div', { class: 'splitter', role: 'separator', 'aria-orientation': 'horizontal', 'aria-label': label, title: label, tabindex: '0' });
  const height = (e) => e.getBoundingClientRect().height;
  const set = (px) => { pane.style.flex = `0 0 ${px}px`; };
  const move = (px) => { const x = fit(px, height(pane) + height(other)); set(x); return x; };
  const keep = (px) => { if (key) try { localStorage.setItem(key, String(px)); } catch { /* full or off: it is only a height */ } };
  bar.addEventListener('pointerdown', (e) => {
    if (e.button) return;
    e.preventDefault(); // no text is selected on the way
    bar.focus();
    bar.setPointerCapture(e.pointerId);
    const from = e.clientY, start = height(pane);
    let last = 0;
    const drag = (ev) => { last = move(start + (above ? 1 : -1) * (ev.clientY - from)); };
    const end = () => {
      bar.removeEventListener('pointermove', drag);
      for (const x of ['pointerup', 'pointercancel']) bar.removeEventListener(x, end);
      if (last) keep(last);
    };
    bar.addEventListener('pointermove', drag);
    for (const x of ['pointerup', 'pointercancel']) bar.addEventListener(x, end);
  });
  bar.addEventListener('keydown', (e) => {
    const down = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!down) return;
    e.preventDefault();
    keep(move(height(pane) + (above ? 20 : -20) * down));
  });
  let old = 0;
  try { old = key ? Number(localStorage.getItem(key)) : 0; } catch { /* as above */ }
  if (old >= least) set(old);
  return bar;
}
