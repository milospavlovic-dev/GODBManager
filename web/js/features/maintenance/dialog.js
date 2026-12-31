import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

// taskDialog is the dialog of a maintenance task: the databases, the options
// of the task, and the script they make, always in view (ADR-0007, 0019).
//
// The first argument is where it runs: db is the database it was opened on,
// or null for the server; features are those of the server; call(name, data); names() lists the databases;
// onJob(job) follows the job. The second is the task:
//   kind, title, text
//   nodes      what goes in the form, after the databases
//   options()  the options, for engine.Task
//   rules()    turns off what cannot be combined
//   job()      the title of the job, without the databases
//   note(name) a few words next to the name of a database
//   load()     what to wait for before the first script
//   fill(o)    puts options in the form
// With step the dialog edits a step of a plan: step.task is the one there is,
// if any, and step.onSave(task) takes the new one.
export function taskDialog({ db, env, call, names, onScript, onJob, step }, task) {
  const M = t.mt;
  let script = '', asked = 0, busy = false, timer = 0;
  const mode = h('select', { id: 'mt-mode' }, Object.entries(M.sets).map(([v, text]) => h('option', { value: v, text })));
  mode.value = db ? 'list' : 'user';
  const list = h('div', { class: 'mt-list', role: 'group', 'aria-label': M.databases });
  const checks = new Map();
  const addName = (name, on) => {
    const box = h('input', { type: 'checkbox' }), note = h('span', { class: 'muted' });
    box.checked = on;
    checks.set(name, { box, note });
    list.append(h('label', { class: 'gs-check' }, box, name, note));
  };
  if (db) addName(db, true);
  const old = step?.task;
  if (old) {
    mode.value = old.databases.mode;
    for (const n of old.databases.names || []) addName(n, true); // also those that are gone now
    task.fill(old[task.kind]);
  }
  // SQL Server Agent runs the job on the server, whatever happens here.
  // GODBManager runs it itself only where there is no Agent.
  const by = h('select', { id: 'mt-by' }, h('option', { value: 'agent', text: M.byAgent }), h('option', { value: 'us', text: M.byUs }));
  const byNote = h('div', { class: 'mt-note muted' });
  const explain = (why = '') => { byNote.textContent = [why, by.value === 'agent' ? M.byAgentNote : M.byUsNote].filter(Boolean).join(' '); };
  explain();
  const preview = h('pre', { class: 'dg-script mt-script', tabindex: '0', 'aria-label': M.script });
  const status = h('div', { class: 'form-status', role: 'status' });
  const btnRun = h('button', { class: 'primary', text: step ? t.ok : M.run, title: step ? null : M.runTitle, onclick: run });
  const btnScript = h('button', { text: t.scriptToWindow, onclick: () => { close(); onScript(script); } });
  const btnCopy = h('button', { text: t.copyScript, onclick: () => copyText(script).catch(() => fail(t.noClipboard)) });
  const btnCancel = h('button', { text: t.cancel, onclick: () => close() });
  const form = h('div', { class: 'mt-form' },
    h('label', { for: 'mt-mode', text: M.databases }), mode, list, ...task.nodes,
    ...(step ? [] : [h('label', { for: 'mt-by', text: M.by }), by, byNote]));
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide', 'aria-label': task.title },
    h('div', { class: 'dialog-title' }, task.title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: task.text }), form, preview), status,
    h('div', { class: 'dialog-buttons' }, step ? null : btnScript, btnCopy, h('span', { class: 'spacer' }), btnRun, btnCancel));

  const picks = () => mode.value === 'list' || mode.value === 'except';
  const build = () => ({
    kind: task.kind,
    databases: { mode: mode.value, names: picks() ? [...checks].filter(([, c]) => c.box.checked).map(([n]) => n) : [] },
    [task.kind]: task.options(),
  });

  function close() { clearTimeout(timer); asked = -1; dlg.close(); dlg.remove(); }
  function fail(text) { status.className = 'form-status error'; status.textContent = text; }
  const ready = (on) => { btnRun.disabled = btnScript.disabled = btnCopy.disabled = !on; };

  async function write() {
    list.hidden = !picks();
    task.rules?.();
    if (task.note) for (const [name, c] of checks) c.note.textContent = task.note(name);
    const n = ++asked;
    ready(false);
    try {
      const r = await call('task.script', { task: build() });
      if (n !== asked) return;
      script = preview.textContent = r.script;
      status.className = 'form-status';
      status.textContent = '';
      ready(true);
    } catch (e) {
      if (n !== asked) return;
      script = preview.textContent = '';
      fail(e.message);
    }
  }

  async function run() {
    if (busy) return;
    if (step) { const x = build(); close(); step.onSave(x); return; }
    busy = true;
    ready(false);
    try {
      const x = build(), chosen = x.databases.names;
      const what = x.databases.mode === 'list' ? chosen.slice(0, 3).join(', ') + (chosen.length > 3 ? ` +${chosen.length - 3}` : '') : M.sets[x.databases.mode];
      const job = await call('task.run', { task: x, script, agent: by.value === 'agent', title: `${task.job?.() ?? task.title}: ${what}` });
      close();
      onJob(job);
    } catch (e) { fail(e.message); ready(true); }
    busy = false;
  }

  onEscape(dlg, () => { if (!busy) close(); });
  form.addEventListener('change', (e) => { if (e.target === by) explain(); else write(); });
  form.addEventListener('input', (e) => {
    if (!e.target.matches('input[type=text], input[type=number]')) return;
    // The script in view is no longer the one of the form.
    asked++;
    ready(false);
    clearTimeout(timer);
    timer = setTimeout(write, 200);
  });
  document.body.append(dlg);
  dlg.showModal();
  mode.focus();
  list.hidden = !picks();
  ready(false);
  const open = () => asked >= 0;
  if (!step) call('task.agent-ready', {}).then(({ why }) => {
    if (!why) return;
    by.value = 'us';
    by.querySelector('[value=agent]').disabled = true;
    explain(why);
  }).catch(() => {});
  Promise.all([
    names().then((all) => { for (const n of all) if (!checks.has(n) && n !== 'tempdb') addName(n, false); }),
    task.load?.(),
  ]).then(() => { if (open()) write(); }, (e) => { if (open()) write().then(() => fail(e.message)); });
}

// checkBox is a check box of the form, with its label.
export function checkBox(text, hint, on = false) {
  const box = h('input', { type: 'checkbox' });
  box.checked = on;
  return { box, label: h('label', { class: 'gs-check', title: hint }, box, text), get on() { return box.checked && !box.disabled; } };
}
