import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { t } from '../../i18n/en.js';
import { sure } from '../../ui/sure.js';
import { onEscape } from '../../ui/escape.js';

// sqlStepDialog edits a T-SQL step of a plan. See taskDialog for where.
export function sqlStepDialog({ env, call, names, step }) {
  const S = t.mp.sql, old = step.task?.sql;
  const name = h('input', { type: 'text', id: 'mp-sql-name', maxlength: '100', autocomplete: 'off', spellcheck: 'false' });
  const db = h('select', { id: 'mp-sql-db' });
  const text = h('textarea', { class: 'mp-sql', 'aria-label': S.script, spellcheck: 'false', autocomplete: 'off' });
  const add = (n) => { if (![...db.options].some((o) => o.value === n)) db.append(h('option', { value: n, text: n })); };
  add(old?.database || 'master');
  name.value = old?.name || '';
  text.value = old?.text || '';
  const before = JSON.stringify([name.value, db.value, text.value]);
  const status = h('div', { class: 'form-status', role: 'status' });
  const close = () => { dlg.close(); dlg.remove(); };
  const cancel = async () => { if (JSON.stringify([name.value, db.value, text.value]) === before || await sure('discard', t.mp.confirmStep)) close(); };
  const btnOk = h('button', { class: 'primary', text: t.ok, onclick: async () => {
    const task = { kind: 'sql', databases: { mode: 'list' }, sql: { name: name.value.trim(), database: db.value, text: text.value } };
    btnOk.disabled = true;
    try { await call('task.script', { task }); close(); step.onSave(task); } catch (e) {
      status.className = 'form-status error';
      status.textContent = e.message;
      btnOk.disabled = false;
    }
  } });
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide', 'aria-label': S.title },
    h('div', { class: 'dialog-title' }, S.title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: S.text }),
      h('div', { class: 'mt-form' }, h('label', { for: name.id, text: S.name }), name, h('label', { for: db.id, text: S.database }), db, text)), status,
    h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btnOk, h('button', { text: t.cancel, onclick: cancel })));
  onEscape(dlg, cancel);
  document.body.append(dlg);
  dlg.showModal();
  name.focus();
  names().then((all) => all.forEach(add), (e) => { status.className = 'form-status error'; status.textContent = e.message; });
}
