import { h } from '../core/dom.js';
import { t } from '../i18n/en.js';
import { envBadge } from '../core/env.js';
import { onEscape } from './escape.js';

// askDialog asks a question with a few answers: buttons is a list of
// [id, label, class]; Cancel is always there and has the focus unless a
// button is primary, so that Enter pressed too early does no harm. type is
// a word that must be typed before the buttons work. Resolves with the id or
// null.
export function askDialog({ title, env = '', text, code = '', body = null, type = '', buttons, cancelText = t.cancel }) {
  return new Promise((resolve) => {
    const done = (v) => { dlg.close(); dlg.remove(); resolve(v); };
    const list = buttons.map(([id, label, cls]) => h('button', { type: 'button', class: cls || null, text: label, onclick: () => done(id) }));
    const cancel = h('button', { type: 'button', text: cancelText, onclick: () => done(null) });
    const input = type ? h('input', { type: 'text', autocomplete: 'off', spellcheck: 'false', id: 'ask-type' }) : null;
    const allow = () => { const ok = !input || input.value.trim().toLowerCase() === type.toLowerCase(); list.forEach((b) => { b.disabled = !ok; }); return ok; };
    if (input) {
      input.addEventListener('input', allow);
      input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); if (allow()) done(buttons[0][0]); } });
    }
    allow();
    const dlg = h('dialog', { class: 'connect-dialog dg-dialog', 'aria-label': title },
      h('div', { class: 'dialog-title' + (env ? ' env-' + env : '') }, title, envBadge(env)),
      h('div', { class: 'dg-dialog-body' }, h('p', { text }), code ? h('pre', { class: 'dg-script', text: code }) : null, body,
        input ? h('label', { class: 'ask-type', for: 'ask-type' }, h('span', { text: t.typeToConfirm(type) }), input) : null),
      h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), list, cancel));
    onEscape(dlg, () => { done(null); });
    dlg.addEventListener('close', () => { dlg.remove(); resolve(null); }); // the browser may close it by itself
    document.body.append(dlg);
    dlg.showModal();
    (input || list.find((b) => b.classList.contains('primary')) || cancel).focus();
  });
}
