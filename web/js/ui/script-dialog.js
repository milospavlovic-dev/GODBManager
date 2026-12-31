import { h } from '../core/dom.js';
import { envBadge } from '../core/env.js';
import { copyText } from '../core/clipboard.js';
import { t } from '../i18n/en.js';
import { onEscape } from './escape.js';

// scriptDialog shows the T-SQL an action is going to run (ADR-0007): Run,
// Script to New Query Window, Copy Script or Cancel. run() does the work; if
// it throws, the dialog stays open with the error. onScript opens the script
// in the editor; without it the button is left out. env marks the dialog
// with the environment of the connection. danger marks the button that runs
// it and leaves the focus on Cancel; type is a word that must be typed first,
// asked for with typeText. Resolves with 'run',
// 'script' or null.
export function scriptDialog({ title, text, script, okText = t.run, env = '', danger = false, type = '', typeText = '', run = null, onScript = null }) {
  return new Promise((resolve) => {
    let busy = false;
    const status = h('div', { class: 'form-status', role: 'status' });
    const done = (v) => { dlg.close(); dlg.remove(); resolve(v); };
    const btnRun = h('button', { class: danger ? 'danger' : 'primary', text: okText, onclick: async () => {
      if (!typed()) return;
      if (!run) { done('run'); return; }
      busy = true;
      buttons.forEach((b) => { b.disabled = true; });
      status.className = 'form-status';
      status.textContent = t.executing;
      try { await run(); done('run'); return; } catch (e) {
        status.className = 'form-status error';
        status.textContent = e.message;
      }
      busy = false;
      buttons.forEach((b) => { b.disabled = false; });
      allow();
      btnCancel.focus();
    } });
    const btnScript = onScript ? h('button', { text: t.scriptToWindow, onclick: () => { onScript(script); done('script'); } }) : null;
    const btnCopy = h('button', { text: t.copyScript, onclick: () => copyText(script) });
    const btnCancel = h('button', { text: t.cancel, onclick: () => done(null) });
    const buttons = [btnRun, btnScript, btnCopy, btnCancel].filter(Boolean);
    const input = type ? h('input', { type: 'text', autocomplete: 'off', spellcheck: 'false' }) : null;
    const typed = () => !input || input.value.trim().toLowerCase() === type.toLowerCase();
    const allow = () => { btnRun.disabled = !typed(); };
    if (input) {
      input.addEventListener('input', allow);
      input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); if (!busy && typed()) btnRun.click(); } });
    }
    allow();
    const dlg = h('dialog', { class: 'connect-dialog dg-dialog wide', 'aria-label': title },
      h('div', { class: 'dialog-title' }, title, envBadge(env)),
      h('div', { class: 'dg-dialog-body' }, h('p', { text }), h('pre', { class: 'dg-script', tabindex: '0', text: script }),
        input ? h('label', { class: 'ask-type' }, h('span', { text: typeText || t.typeToConfirm(type) }), input) : null),
      status,
      h('div', { class: 'dialog-buttons' }, btnScript, btnCopy, h('span', { class: 'spacer' }), btnRun, btnCancel));
    onEscape(dlg, () => { if (!busy) done(null); });
    document.body.append(dlg);
    dlg.showModal();
    (input || (danger ? btnCancel : btnRun)).focus();
  });
}
