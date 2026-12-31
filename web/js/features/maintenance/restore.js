import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { copyText } from '../../core/clipboard.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { fileDialog } from './file-dialog.js';
import { checkBox } from './dialog.js';
import { onEscape } from '../../ui/escape.js';

// restoreDialog is Restore Database (ADR-0020). The server finds the backups
// that are needed and writes the script; every change in the form asks for a
// new plan. See taskDialog for where.
export function restoreDialog({ db, env, call, onScript, onJob }) {
  const R = t.rs, M = t.mt;
  let plan = null, sets = null, asked = 0, timer = 0, busy = false, moves = {}, targetTyped = false;
  const select = (id, options) => h('select', { id }, options.map(([value, text]) => h('option', { value, text })));
  const input = (id, more = {}) => h('input', { type: 'text', id, spellcheck: 'false', autocomplete: 'off', ...more });
  const row = (text, control, title = '') => [h('label', { for: control.id, text, title }), control];
  const from = select('rs-from', Object.entries(R.froms));
  const database = h('select', { id: 'rs-db' });
  const files = h('textarea', { id: 'rs-files', rows: '3', spellcheck: 'false', placeholder: R.filesHint });
  const btnRead = h('button', { text: R.read, onclick: () => readSets() });
  const btnBrowse = h('button', { text: R.browse, title: R.browseTitle, onclick: browse });
  const filesRow = h('div', { class: 'rs-files' }, files, h('div', { class: 'rs-files-buttons' }, btnBrowse, btnRead));
  const to = select('rs-to', Object.entries(R.tos));
  const time = h('input', { type: 'datetime-local', id: 'rs-time', step: '1' });
  const set = h('select', { id: 'rs-set' });
  const target = input('rs-target', { maxlength: '123' });
  const overwrite = checkBox(...R.overwrite), tail = checkBox(...R.tail, true), verify = checkBox(...R.verify, true), noRecovery = checkBox(...R.noRecovery);
  const by = select('mt-by', [['agent', M.byAgent], ['us', M.byUs]]);
  const steps = h('ol', { class: 'rs-steps' }), places = h('div', { class: 'rs-places' }), warn = h('div', { class: 'rs-warn' });
  const preview = h('pre', { class: 'dg-script mt-script', tabindex: '0', 'aria-label': M.script });
  const status = h('div', { class: 'form-status', role: 'status' });
  const btnRun = h('button', { class: 'primary', text: R.run, onclick: run });
  const btnScript = h('button', { text: t.scriptToWindow, onclick: () => { close(); onScript(plan.script); } });
  const btnCopy = h('button', { text: t.copyScript, onclick: () => copyText(plan.script).catch(() => fail(t.noClipboard)) });
  const btnCancel = h('button', { text: t.cancel, onclick: () => close() });
  const timeRow = row(R.time, time, R.timeTitle), setRow = row(R.set, set), fileRow = row(R.files, files);
  fileRow[1] = filesRow;
  const form = h('div', { class: 'mt-form rs-form' }, ...row(R.from, from), ...fileRow, ...row(R.database, database), ...row(R.to, to), ...timeRow, ...setRow,
    ...row(R.target, target), overwrite.label, tail.label, verify.label, noRecovery.label);
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide rs-dialog', 'aria-label': R.title },
    h('div', { class: 'dialog-title' }, R.title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, form, warn, h('h3', { text: R.steps }), steps, h('h3', { text: R.places }), places,
      h('div', { class: 'mt-form' }, ...row(M.by, by)), h('h3', { text: M.script }), preview), status,
    h('div', { class: 'dialog-buttons' }, btnScript, btnCopy, h('span', { class: 'spacer' }), btnRun, btnCancel));

  function close() { clearTimeout(timer); asked = -1e9; dlg.close(); dlg.remove(); }
  function fail(text) { status.className = 'form-status error'; status.textContent = text; }
  const quiet = () => { status.className = 'form-status'; status.textContent = ''; };
  const ready = (on) => { btnRun.disabled = btnScript.disabled = btnCopy.disabled = !on; };
  const source = () => ({ database: database.value, files: from.value === 'files' ? files.value.split('\n').map((x) => x.trim()).filter(Boolean) : [] });
  const request = () => ({
    source: source(), to: to.value, time: time.value, set: set.value, target: target.value.trim(), overwrite: overwrite.on,
    tail: tail.on, verify: verify.on, noRecovery: noRecovery.on, moves,
  });

  // rules shows the fields that are for what is chosen.
  function rules() {
    for (const [list, on] of [[fileRow, from.value === 'files'], [timeRow, to.value === 'time'], [setRow, to.value === 'set']]) list.forEach((e) => { e.hidden = !on; });
    tail.box.disabled = !overwrite.on;
  }

  // The paths stay when one of them was typed: it may be what is wrong.
  function clear() {
    plan = null;
    ready(false);
    preview.textContent = '';
    steps.replaceChildren();
    if (!Object.keys(moves).length) places.replaceChildren();
    warn.replaceChildren();
  }

  async function browse() {
    const paths = await fileDialog({ env, call, paths: source().files });
    if (!paths) return;
    files.value = paths.join('\n');
    readSets();
  }

  // readSets reads which backups there are.
  async function readSets() {
    rules();
    const n = ++asked, src = source();
    moves = {};
    clear();
    if (from.value === 'files' && !src.files.length) { sets = null; database.replaceChildren(); set.replaceChildren(); quiet(); return; }
    status.className = 'form-status';
    status.textContent = R.reading;
    try {
      const x = await call('restore.sets', { source: src });
      if (n !== asked) return;
      sets = x;
    } catch (e) { if (n === asked) fail(e.message); return; }
    const names = sets.databases;
    if (sets.database && !names.includes(sets.database)) names.unshift(sets.database);
    database.replaceChildren(...names.map((name) => h('option', { value: name, text: name })));
    if (!sets.database && names.length) { database.value = names[0]; readSets(); return; }
    database.value = sets.database;
    set.replaceChildren(...sets.sets.slice(0, 500).map((s) => h('option', { value: s.id, disabled: !!s.problem, text: `${s.finish}  ${R.types[s.type]}${s.copyOnly ? ', copy-only' : ''}${s.problem ? ' – ' + s.problem : ''}` })));
    const first = sets.sets.find((s) => !s.problem);
    if (first) { set.value = first.id; time.value = first.start.replace(' ', 'T'); }
    if (!targetTyped) target.value = sets.database ? `${sets.database}_restored` : '';
    moves = {};
    if (!sets.sets.length) { fail(R.none); return; }
    makePlan();
  }

  async function makePlan() {
    rules();
    const n = ++asked;
    ready(false);
    try {
      const x = await call('restore.plan', { request: request() });
      if (n !== asked) return;
      plan = x;
    } catch (e) {
      if (n !== asked) return;
      clear();
      fail(e.message);
      return;
    }
    quiet();
    preview.textContent = plan.script;
    btnRun.className = plan.replaces ? 'danger' : 'primary';
    warn.replaceChildren(h('div', {}, R.reaches, h('strong', { text: plan.reaches })), ...(plan.warnings || []).map((w) => h('div', { class: 'warn', text: w })));
    steps.replaceChildren(...plan.steps.map((s) => h('li', {}, `${R.types[s.type]}, ${s.finish}  `, h('span', { class: 'muted', text: s.file }))));
    // What the user types in must stay under the cursor.
    if (!places.contains(document.activeElement)) {
      places.replaceChildren(...plan.files.flatMap((f, i) => {
        const e = input('rs-place-' + i, { title: R.wasAt(f.from) });
        e.value = f.path;
        e.addEventListener('input', () => { moves = { ...moves, [f.name]: e.value.trim() }; });
        return row(f.name, e);
      }));
    }
    ready(true);
  }

  async function run() {
    if (busy || !plan) return;
    const r = request(), { script, replaces } = plan;
    const start = async () => { job = await call('restore.run', { request: r, script, confirm: replaces ? r.target : '', agent: by.value === 'agent' }); };
    let job;
    busy = true;
    ready(false);
    try {
      if (replaces) {
        const how = await scriptDialog({ title: R.replaceTitle(r.target), text: [R.replaceText(r.target, plan.reaches), ...plan.warnings].join('\n'), script, okText: R.replace, env,
          danger: true, type: r.target, typeText: R.typeName(r.target), run: start });
        if (how !== 'run') { busy = false; ready(true); return; }
      } else await start();
      close();
      onJob(job);
    } catch (e) { fail(e.message); ready(true); }
    busy = false;
  }

  const later = () => { asked++; ready(false); clearTimeout(timer); timer = setTimeout(makePlan, 400); };
  onEscape(dlg, () => { if (!busy) close(); });
  form.addEventListener('change', (e) => {
    if (e.target === files) return; // Read Files does it
    if (e.target === from || e.target === database) {
      if (e.target === from) database.replaceChildren(...(from.value === 'history' && db ? [h('option', { value: db, text: db })] : []));
      readSets();
    } else if (e.target !== target && e.target !== time) makePlan();
  });
  target.addEventListener('input', () => { targetTyped = true; moves = {}; later(); });
  time.addEventListener('input', later);
  places.addEventListener('input', later);
  document.body.append(dlg);
  dlg.showModal();
  to.focus();
  if (db) database.append(h('option', { value: db, text: db }));
  call('task.agent-ready', {}).then(({ why }) => {
    if (!why) return;
    by.value = 'us';
    by.querySelector('[value=agent]').disabled = true;
    by.title = why;
  }).catch(() => {});
  readSets();
}
