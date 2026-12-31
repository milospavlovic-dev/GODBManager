import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { checkBox } from '../maintenance/dialog.js';
import { scheduleForm } from '../maintenance/schedule-form.js';
import { duration, stopNote } from './run-text.js';
import { sure } from '../../ui/sure.js';
import { onEscape } from '../../ui/escape.js';

// The windows of a job of SQL Server Agent (ADR-0023). See placeOf for env,
// call, names and onScript.

const every = 2000; // ms between looks at a job that runs

function frame(title, env, cls, body, buttons, onClose) {
  const status = h('div', { class: 'form-status', role: 'status' });
  const dlg = h('dialog', { class: `connect-dialog dg-dialog mt-dialog wide ${cls}`, 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)), h('div', { class: 'dg-dialog-body' }, body), status, h('div', { class: 'dialog-buttons' }, buttons));
  onEscape(dlg, onClose);
  document.body.append(dlg);
  dlg.showModal();
  return { dlg, say: (text, kind = '') => { status.className = `form-status ${kind}`; status.textContent = text; }, close: () => { dlg.close(); dlg.remove(); } };
}
const input = (id, value, max) => { const e = h('input', { type: 'text', id, maxlength: String(max), autocomplete: 'off', spellcheck: 'false' }); e.value = value; return e; };
const number = (id, value, max) => { const e = h('input', { type: 'number', id, min: '0', max: String(max) }); e.value = String(value); return e; };
const select = (id, options, value) => { const e = h('select', { id }, options.map(([v, text]) => h('option', { value: v, text }))); e.value = String(value); return e; };
const row = (text, e) => [h('label', { for: e.id, text }), e];

export async function jobDialog({ env, call, names, onScript, onSaved, server }, id = '') {
  const J = t.job, M = t.mp;
  const [job, ops] = await Promise.all([call('agentjob.get', { id }), call('operator.list', {})]);
  const { owners } = job;
  delete job.owners;
  const custom = job.schedule.kind === 'custom';
  const name = input('aj-name', job.name, 128), about = input('aj-about', job.description, 512);
  const list = owners.map((n) => [n, n]);
  if (!owners.includes(job.owner)) list.unshift([job.owner, job.owner || J.noOwner]);
  const owner = select('aj-owner', list, job.owner);
  const mail = ops.operators.map((o) => [o.name, o.enabled ? o.name : M.off1(o.name)]);
  const notify = select('aj-notify', [['', M.nobody], ...mail], job.notify);
  const enabled = checkBox(...J.enabled, job.enabled);
  const note = h('p', { class: 'op-mail' });
  const steps = h('ol', { class: 'mp-steps' }), when = h('div', { class: 'mp-form' });
  const read = () => ({ ...job, name: name.value.trim(), description: about.value.trim(), owner: owner.value, notify: notify.value, enabled: enabled.on });
  const before = JSON.stringify(read());
  const cancel = async () => { if (JSON.stringify(read()) === before || await sure('discard', J.confirmClose, env)) close(); };

  const showMail = () => { note.hidden = !notify.value || !ops.mail?.length; note.textContent = [t.op.mail, ...(ops.mail || [])].join(' '); };
  notify.addEventListener('change', showMail);
  const button = (text, label, disabled, onclick) => h('button', { text, title: label, 'aria-label': label, disabled, onclick });
  const showSteps = () => {
    const n = job.steps.length;
    const move = (i, by) => () => { job.steps.splice(i + by, 0, ...job.steps.splice(i, 1)); showSteps(); };
    steps.replaceChildren(...job.steps.map((s, i) => h('li', {},
      h('div', { class: 'what' }, h('strong', { text: `${i + 1}. ${s.name}` }), h('span', { text: [s.subsystem === 'TSQL' ? s.database : s.subsystem, s.command.trim().split('\n')[0].slice(0, 100)].join(': ') }),
        i < n - 1 && s.onFail !== 2 ? h('span', { text: J.ifFails(J.onFail[s.onFail]) }) : null),
      h('button', { text: M.edit, onclick: () => edit(i) }), button('↑', M.up, job.fixed || i === 0, move(i, -1)), button('↓', M.down, job.fixed || i === n - 1, move(i, 1)),
      button('×', M.remove, job.fixed, () => { job.steps.splice(i, 1); showSteps(); }))));
    if (!n) steps.append(h('li', { class: 'muted', text: J.noSteps }));
  };
  const edit = (i) => stepDialog({ env, names }, job.steps[i], job.steps, (s) => { if (i === undefined) job.steps.push(s); else job.steps[i] = s; showSteps(); });
  const save = h('button', { class: 'primary', text: M.save, onclick: async () => {
    say('');
    save.disabled = true;
    try {
      const data = read(), { script } = await call('agentjob.script', { job: data });
      const how = await scriptDialog({ title: J.saveTitle(data.name), text: J.saveText(server), script, okText: M.saveNow, env, onScript, run: () => call('agentjob.save', { job: data, script }) });
      if (how) close();
      if (how === 'run') onSaved();
    } catch (e) { say(e.message, 'error'); }
    save.disabled = false;
  } });
  const add = h('button', { text: J.addStep, disabled: job.fixed, onclick: () => edit() });
  showSteps();
  showMail();
  scheduleForm(when, job.schedule, custom, (s) => { job.schedule = s; });
  const { say, close } = frame(id ? J.title(job.name) : J.add, env, 'aj-dialog', [
    h('div', { class: 'op-form' }, row(J.name, name), row(J.about, about), row(J.owner, owner), row(M.notify, notify), enabled.label), note,
    h('h3', { text: M.steps }), job.fixed ? h('p', { class: 'muted', text: J.fixed }) : null, steps, h('div', { class: 'aj-add' }, add),
    h('h3', { text: M.schedule }), when], [h('span', { class: 'spacer' }), save, h('button', { text: t.cancel, onclick: cancel })], cancel);
  name.focus();
}

function stepDialog({ env, names }, old, all, onSave) {
  const J = t.job, s = old || { id: 0, name: '', subsystem: 'TSQL', database: 'master', command: '', onFail: 2, retries: 0, retryWait: 0 };
  const sql = s.subsystem === 'TSQL';
  const name = input('as-name', s.name, 128), db = select('as-db', [[s.database, s.database]], s.database);
  const command = h('textarea', { class: 'mp-sql', id: 'as-command', 'aria-label': J.command, spellcheck: 'false', autocomplete: 'off' });
  command.value = s.command;
  // Where the job goes after a jump is not shown here, only kept.
  const onFail = select('as-fail', Object.entries(J.onFail).filter(([k]) => k !== '4' || s.onFail === 4), s.onFail);
  const retries = number('as-retries', s.retries, 100), wait = number('as-wait', s.retryWait, 1440);
  const read = () => ({ ...s, name: name.value.trim(), database: sql ? db.value : s.database, command: command.value, onFail: +onFail.value, retries: +retries.value || 0, retryWait: +wait.value || 0 });
  const before = JSON.stringify(read());
  const cancel = async () => { if (JSON.stringify(read()) === before || await sure('discard', J.confirmStep, env)) close(); };
  const ok = h('button', { class: 'primary', text: t.ok, onclick: () => {
    const x = read();
    if (!x.name) say(J.needName, 'error');
    else if (all.some((o) => o !== old && o.name.toLowerCase() === x.name.toLowerCase())) say(J.sameName, 'error');
    else if (!x.command.trim()) say(J.needCommand, 'error');
    else { close(); onSave(x); }
  } });
  const { say, close } = frame(old ? J.stepTitle(s.name) : J.newStep, env, '', [
    h('div', { class: 'op-form' }, row(J.stepName, name), sql ? row(t.mp.sql.database, db) : [h('span', { text: J.kind }), h('span', { text: s.subsystem })], row(J.whenFails, onFail),
      row(J.retries, retries), row(J.wait, wait)), h('p', { class: 'muted', text: J.goOnNote }), command],
  [h('span', { class: 'spacer' }), ok, h('button', { text: t.cancel, onclick: cancel })], cancel);
  name.focus();
  if (sql) names().then((list) => { for (const n of list) if (n !== s.database) db.append(h('option', { value: n, text: n })); }, (e) => say(e.message, 'error'));
}

// historyDialog shows the last runs, and follows one that is going on.
// onEnded() is called when it ends, for the colour in the tree.
export async function historyDialog({ env, call, name, onEnded }, id) {
  const J = t.job;
  let runs = [], at = 0, timer = 0, closed = false, live = false, ending = 0;
  const list = h('div', { class: 'aj-runs', role: 'listbox', 'aria-label': J.runs }), detail = h('div', { class: 'aj-run' });
  const state = (r) => h('b', { class: `aj-${r.state}`, text: J.states[r.state] || r.state });
  const show = () => {
    list.replaceChildren(...runs.map((r, i) => h('button', { role: 'option', 'aria-selected': String(i === at), onclick: () => { at = i; show(); } }, h('span', { text: r.time }), state(r), h('span', { text: duration(r.seconds) }))));
    const r = runs[at];
    if (!r) { detail.replaceChildren(h('p', { class: 'muted', text: J.never })); return; }
    detail.replaceChildren(...[...(r.steps || []), { ...r, name: J.whole }].filter((x) => x.message || x.name !== J.whole).map((x) => h('div', { class: 'aj-step' },
      h('div', {}, h('strong', { text: x.name }), ' ', state(x), ' ', h('span', { class: 'muted', text: duration(x.seconds) })), h('pre', { text: x.message }))));
    if (r.state === 'running') detail.append(h('p', { class: 'muted', text: J.going }));
  };
  const load = async () => {
    clearTimeout(timer);
    try {
      const next = await call('agentjob.history', { id });
      if (closed) return;
      if (next.length > runs.length && at > 0) at += next.length - runs.length; // the same run stays selected
      runs = next;
      const top = list.scrollTop;
      show();
      list.scrollTop = top;
      say('');
      // Agent writes the end of a run a moment after it has ended.
      ending = live && runs[0]?.state === 'interrupted' ? ending + 1 : 0;
      const now = runs[0]?.state === 'running' || ending > 0 && ending < 4;
      stop.disabled = !now;
      start.disabled = now;
      if (live && !now) onEnded();
      live = now;
      if (now) timer = setTimeout(load, every);
    } catch (e) {
      if (closed) return;
      say(e.message, 'error');
      if (live) timer = setTimeout(load, every); // the job goes on, and so does this
    }
  };
  const act = (what, ask) => async () => {
    if (!await sure(what, ask(name) + (what === 'stop' ? stopNote(name) : ''), env)) return;
    try { await call(`agentjob.${what}`, { id, title: name }); at = 0; live = true; await load(); } catch (e) { say(e.message, 'error'); }
  };
  const start = h('button', { text: J.start, onclick: act('start', J.confirmStart) }), stop = h('button', { text: J.stop, disabled: true, onclick: act('stop', J.confirmStop) });
  const shut = () => { closed = true; clearTimeout(timer); close(); };
  const { say, close } = frame(J.history(name), env, 'aj-history', h('div', { class: 'aj-two' }, list, detail),
    [start, stop, h('button', { text: J.refresh, onclick: load }), h('span', { class: 'spacer' }), h('button', { text: t.close, onclick: shut })], shut);
  await load();
}
