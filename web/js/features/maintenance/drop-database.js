import { h } from '../../core/dom.js';
import { copyText } from '../../core/clipboard.js';
import { envBadge } from '../../core/env.js';
import { t } from '../../i18n/en.js';
import { checkBox } from './dialog.js';
import { onEscape } from '../../ui/escape.js';

// dropDatabaseDialog deletes a database (ADR-0026). It opens at once: a slow
// server can take long to answer. The script comes first, then what is known
// about the database, which nothing waits for. The name has to be typed on
// every server, not only in production.
export function dropDatabaseDialog({ env, call, onScript, onSaved, name, server }) {
  const D = t.dd, title = D.title(name);
  let script = '', asked = 0, busy = false;
  const close = checkBox(...D.close), history = checkBox(...D.history);
  const notes = h('p', { class: 'dd-notes' }), info = h('p', { class: 'dd-notes muted', text: D.reading });
  const preview = h('pre', { class: 'dg-script', tabindex: '0', 'aria-label': t.mt.script });
  const typed = h('input', { type: 'text', id: 'dd-name', autocomplete: 'off', spellcheck: 'false' });
  const status = h('div', { class: 'form-status', role: 'status' });
  const btnRun = h('button', { class: 'danger', text: D.run, onclick: run });
  const btnScript = h('button', { text: t.scriptToWindow, onclick: () => { done(); onScript(script); } });
  const btnCopy = h('button', { text: t.copyScript, onclick: () => copyText(script).catch(() => say(t.noClipboard, true)) });
  const btnCancel = h('button', { text: t.cancel, onclick: () => done() });
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog wide', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: D.text(name, server) }), info, notes,
      h('div', { class: 'dd-options' }, close.label, history.label), preview,
      h('label', { class: 'ask-type', for: 'dd-name' }, h('span', { text: D.type(name) }), typed)), status,
    h('div', { class: 'dialog-buttons' }, btnScript, btnCopy, h('span', { class: 'spacer' }), btnRun, btnCancel));

  const request = () => ({ name, close: close.on, history: history.on });
  function done() { asked = -1e9; dlg.close(); dlg.remove(); }
  function say(text, error = false) { status.className = 'form-status' + (error ? ' error' : ''); status.textContent = text; }
  function allow() {
    btnRun.disabled = busy || !script || typed.value.trim() !== name;
    btnScript.disabled = btnCopy.disabled = busy || !script;
    close.box.disabled = history.box.disabled = typed.disabled = btnCancel.disabled = busy;
  }

  async function plan() {
    const n = ++asked;
    script = preview.textContent = '';
    allow();
    say(D.planning);
    try {
      const p = await call('database.drop-plan', { request: request() });
      if (n !== asked) return;
      script = preview.textContent = p.script;
      notes.textContent = p.notes.join('\n');
      say('');
    } catch (e) { if (n === asked) say(e.message, true); }
    allow();
  }

  async function run() {
    if (btnRun.disabled) return;
    const what = { request: request(), script, confirm: name };
    busy = true;
    allow();
    say(t.executing);
    try { await call('database.drop', what); done(); onSaved(); return; } catch (e) { say(e.message, true); }
    busy = false;
    allow();
  }

  for (const x of [close, history]) x.box.addEventListener('change', plan);
  typed.addEventListener('input', allow);
  typed.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); run(); } });
  onEscape(dlg, () => { if (!busy) done(); });
  document.body.append(dlg);
  dlg.showModal();
  btnCancel.focus();
  plan();
  call('database.drop-info', { request: { name } }).then((x) => {
    info.classList.remove('muted');
    info.textContent = x.notes.join('\n');
  }, (e) => { info.textContent = e.message; });
}
