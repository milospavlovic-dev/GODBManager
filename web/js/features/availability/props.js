import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

// propsDialog changes the settings of an availability group. call goes to
// the primary; onScript opens the script in the editor.
export async function propsDialog({ group, env, call, onScript, onDone }) {
  const P = t.agp, A = t.ag, x = await call('ag.props', { group }), wsfc = x.cluster === 'wsfc';
  const select = (label, options, value) => {
    const e = h('select', { 'aria-label': label }, options.map(([v, text]) => h('option', { value: v, text })));
    e.value = value;
    return e;
  };
  const number = (label, value, min, max) => {
    const e = h('input', { type: 'number', min: String(min), max: String(max), step: '1', 'aria-label': label });
    e.value = value;
    return e;
  };
  const rows = x.replicas.map((r) => {
    const name = (what) => `${what}: ${r.name}`;
    const mode = select(name(A.mode), [['sync', A.sync], ['async', A.async]], r.sync ? 'sync' : 'async');
    const over = select(name(A.failover), wsfc ? [['auto', A.automatic], ['manual', A.manual]] : [['', x.cluster === 'external' ? A.byCluster : A.manual]], wsfc ? (r.automatic ? 'auto' : 'manual') : '');
    // Automatic failover needs synchronous commit.
    const rule = () => { if (mode.value === 'async' && wsfc) over.value = 'manual'; over.disabled = !wsfc || mode.value === 'async'; };
    mode.addEventListener('change', rule);
    rule();
    const read = select(name(A.read), Object.entries(A.reads), r.read), priority = number(name(A.priority), r.priority, 0, 100), timeout = number(name(P.timeout), r.timeout, 5, 3600);
    return { tr: h('tr', {}, h('td', {}, r.name, r.name === x.primary ? h('span', { class: 'muted', text: ` (${A.roles.primary.toLowerCase()})` }) : null), [mode, over, read, priority, timeout].map((e) => h('td', {}, e))),
      get: () => ({ name: r.name, sync: mode.value === 'sync', automatic: over.value === 'auto', read: read.value, priority: whole(priority, name(A.priority)), timeout: whole(timeout, name(P.timeout)) }) };
  });
  const whole = (e, what) => { if (!/^\d{1,5}$/.test(e.value.trim())) throw new Error(P.number(what)); return +e.value; };
  const backup = select(A.backups, Object.entries(A.backupOn), x.backup);
  const required = number(A.required, x.required, 0, x.replicas.length - 1);
  backup.id = 'agp-backup';
  required.id = 'agp-required';
  required.disabled = x.cluster === 'external';
  const status = h('div', { class: 'form-status', role: 'status' });
  const read = () => ({ ...x, backup: backup.value, required: whole(required, A.required), replicas: rows.map((r) => r.get()) });
  const btn = h('button', { class: 'primary', text: t.mp.save, onclick: async () => {
    status.textContent = '';
    btn.disabled = true;
    try {
      const props = read(), { script, warnings } = await call('ag.props-script', { props });
      const how = await scriptDialog({ title: P.saveTitle(group), text: [...warnings.map((w) => `⚠ ${w}`), P.saveText(x.primary)].join('\n\n'), script, okText: t.mp.saveNow, danger: warnings.length > 0, env, onScript,
        run: () => call('ag.props-save', { props, script }) });
      if (how) close();
      if (how === 'run') onDone();
    } catch (e) { status.className = 'form-status error'; status.textContent = e.message; }
    btn.disabled = false;
  } });
  const close = () => { dlg.close(); dlg.remove(); };
  const head = [[A.server], [A.mode, A.modeTitle], [A.failover], [A.read, A.readTitle], [A.priority, A.priorityTitle], [P.timeout, P.timeoutTitle]];
  const title = P.title(group);
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide agp-dialog', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('table', { class: 'agp-table' }, h('thead', {}, h('tr', {}, head.map(([text, tip]) => h('th', { text, title: tip || null })))), h('tbody', {}, rows.map((r) => r.tr))),
      h('div', { class: 'agp-group' }, h('label', { for: backup.id, text: A.backups }), backup, h('label', { for: required.id, text: P.required, title: P.requiredTitle }), required),
      h('p', { class: 'muted', text: P.notes[x.cluster] || '' })), status,
    h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btn, h('button', { text: t.cancel, onclick: close })));
  onEscape(dlg, close);
  document.body.append(dlg);
  dlg.showModal();
  dlg.querySelector('select').focus();
}
