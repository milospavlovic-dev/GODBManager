import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { checkBox } from './dialog.js';
import { onEscape } from '../../ui/escape.js';

// operatorDialog makes an operator, or changes the one with this id. See
// taskDialog for env, call and onScript; onSaved() is called after a change.
export async function operatorDialog({ env, call, onScript, onSaved }, id = 0) {
  const O = t.op;
  const list = await call('operator.list', {});
  const old = list.operators.find((o) => o.id === id);
  if (id && !old) throw new Error(O.gone);
  const text = (name, value, max) => { const e = h('input', { type: 'text', id: name, maxlength: String(max), autocomplete: 'off', spellcheck: 'false' }); e.value = value; return e; };
  const name = text('op-name', old?.name || '', 128), email = text('op-email', old?.email || '', 100);
  const enabled = checkBox(...O.enabled, old ? old.enabled : true);
  const status = h('div', { class: 'form-status', role: 'status' });
  const close = () => { dlg.close(); dlg.remove(); };
  const title = old ? O.edit(old.name) : O.add;
  const btnOk = h('button', { class: 'primary', text: t.mp.save, onclick: async () => {
    const operator = { id, name: name.value.trim(), email: email.value.trim(), enabled: enabled.on };
    btnOk.disabled = true;
    status.textContent = '';
    try {
      const { script } = await call('operator.script', { operator });
      const how = await scriptDialog({ title, text: O.saveText, script, okText: t.mp.saveNow, env, onScript, run: () => call('operator.save', { operator, script }) });
      if (how) close();
      if (how === 'run') onSaved();
    } catch (e) { status.className = 'form-status error'; status.textContent = e.message; }
    btnOk.disabled = false;
  } });
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: O.text }),
      h('div', { class: 'op-form' }, h('label', { for: 'op-name', text: O.name }), name, h('label', { for: 'op-email', text: O.email, title: O.emailTitle }), email, enabled.label),
      list.mail?.length ? h('p', { class: 'op-mail', text: [O.mail, ...list.mail].join('\n') }) : null,
      old?.jobs?.length ? h('p', { class: 'muted', text: O.jobs(old.jobs.join(', ')) }) : null), status,
    h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btnOk, h('button', { text: t.cancel, onclick: close })));
  onEscape(dlg, close);
  document.body.append(dlg);
  dlg.showModal();
  name.focus();
}
