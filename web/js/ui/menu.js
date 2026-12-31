import { h } from '../core/dom.js';

// openMenu shows a context menu at x, y. An item is [label, function],
// [label, items] for a submenu, [label, null] for one that cannot be used
// now, or null for a separator. Keys: up and down,
// right opens a submenu, left closes it, Escape closes everything and calls
// onEscape. A click outside closes it too. Returns { el, close }.
export function openMenu(items, x, y, onEscape) {
  let root = null;
  const outside = (e) => { if (!root?.contains(e.target)) close(); };
  const close = () => { document.removeEventListener('pointerdown', outside, true); root?.remove(); root = null; };

  // level builds one menu; back is called when the left arrow leaves it.
  function level(list, back) {
    let sub = null, subBtn = null, timer = 0;
    const closeSub = () => {
      sub?.remove();
      subBtn?.setAttribute('aria-expanded', 'false');
      sub = subBtn = null;
    };
    const openSub = (btn, children, focus) => {
      clearTimeout(timer);
      if (subBtn !== btn) {
        closeSub();
        subBtn = btn;
        sub = level(children, () => { closeSub(); btn.focus(); });
        // Inside this menu's element, so that it closes and counts as one menu.
        el.append(sub);
        btn.setAttribute('aria-expanded', 'true');
        const r = btn.getBoundingClientRect();
        place(sub, r.right - 2, r.top - 4, r.left + 2);
      }
      if (focus) sub.querySelector('button').focus();
    };
    const buttons = [];
    const el = h('div', { class: 'menu', role: 'menu' }, list.map((it) => {
      if (!it) return h('div', { class: 'menu-sep', role: 'separator' });
      const [label, what] = it;
      if (!what) return h('button', { role: 'menuitem', text: label, disabled: true });
      const children = Array.isArray(what) ? what : null;
      const btn = h('button', { role: 'menuitem', text: label, class: children ? 'menu-parent' : null,
        'aria-haspopup': children ? 'menu' : null, 'aria-expanded': children ? 'false' : null,
        onclick: () => { if (children) openSub(btn, children, true); else { close(); what(); } },
        // A short delay lets the mouse cross other items on its way to the submenu.
        onpointerenter: () => {
          clearTimeout(timer);
          btn.focus({ preventScroll: true }); // one highlight, wherever the mouse or the keys go
          if (subBtn === btn) return;
          timer = setTimeout(() => { if (!el.isConnected) return; if (children) openSub(btn, children, false); else closeSub(); }, sub ? 250 : 120);
        } });
      btn._children = children;
      buttons.push(btn);
      return btn;
    }));
    el.addEventListener('pointerover', (e) => { if (sub?.contains(e.target)) clearTimeout(timer); });
    el.addEventListener('keydown', (e) => {
      const i = buttons.indexOf(document.activeElement);
      const btn = buttons[i];
      if (e.key === 'Escape') { close(); onEscape?.(); }
      else if (e.key === 'ArrowDown') buttons[(i + 1) % buttons.length].focus();
      else if (e.key === 'ArrowUp') buttons[(i - 1 + buttons.length) % buttons.length].focus();
      else if (e.key === 'ArrowRight') { if (btn?._children) openSub(btn, btn._children, true); }
      else if (e.key === 'ArrowLeft') back?.();
      else return;
      e.preventDefault();
      e.stopPropagation();
    });
    return el;
  }

  // place keeps a menu inside the window; left is where its right edge goes
  // when there is no room on the right.
  function place(el, px, py, left) {
    el.style.left = px + 'px';
    el.style.top = py + 'px';
    const r = el.getBoundingClientRect();
    if (r.right > innerWidth) el.style.left = Math.max(0, left === undefined ? innerWidth - r.width - 4 : left - r.width) + 'px';
    if (r.bottom > innerHeight) el.style.top = Math.max(0, innerHeight - r.height - 4) + 'px';
  }

  root = level(items, null);
  document.body.append(root);
  document.addEventListener('pointerdown', outside, true);
  place(root, x, y);
  root.querySelector('button:not(:disabled)')?.focus();
  return { el: root, close };
}
