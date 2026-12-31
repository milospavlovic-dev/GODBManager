import { h } from '../../core/dom.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { envOf } from '../../core/env.js';
import { t } from '../../i18n/en.js';
import { backupDialog } from './backup.js';
import { checkDBDialog } from './checkdb.js';
import { cleanupDialog } from './cleanup.js';
import { indexDialog } from './indexes.js';
import { checkBox } from './dialog.js';
import { newId, newSubplan, scheduleText, stepText } from './plan-model.js';
import { scheduleForm } from './schedule-form.js';
import { sqlStepDialog } from './sql-step.js';
import { sure } from '../../ui/sure.js';

const dialogs = { checkdb: checkDBDialog, backup: backupDialog, indexes: indexDialog, cleanup: cleanupDialog, sql: sqlStepDialog };

// MaintenancePlanTab is the designer of a maintenance plan (ADR-0019 §3). A
// plan is on the server only: nothing changes there before Save.
export class MaintenancePlanTab {
  constructor({ id, profile, planId, serverName, onChange, place, onSaved }) {
    Object.assign(this, { id, profile, planId, serverName, onChange, place, onSaved });
    const M = t.mp;
    this.kind = 'maintenance-plan';
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.dirty = false;
    this.confirmClose = M.confirmClose;
    this.status = { text: '', kind: '' };
    this.at = 0; // the selected subplan
    this.name = h('input', { type: 'text', maxlength: '60', 'aria-label': M.name, spellcheck: 'false', autocomplete: 'off', oninput: () => { this.plan.name = this.name.value.trim(); this.changed(); } });
    this.notify = h('select', { 'aria-label': M.notify, title: M.notifyTitle, onchange: () => { this.plan.notify = this.notify.value; this.changed(); this.mailNote(); } });
    this.mail = h('div', { class: 'mp-mail', hidden: true });
    this.btnSave = h('button', { class: 'primary', text: M.save, onclick: () => this.save() });
    this.btnReload = h('button', { text: M.reload, onclick: async () => { if (!this.dirty || await sure('discard', M.confirmReload, envOf(this.profile))) this.load(this.planId); } });
    this.problems = h('div', { class: 'mp-problems', role: 'alert', hidden: true });
    this.subs = h('div', { class: 'mp-subs', role: 'group', 'aria-label': M.subplans });
    this.edit = h('div', { class: 'mp-edit' });
    this.btnAdd = h('button', { text: M.addSubplan, onclick: () => { this.plan.subplans.push(newSubplan(this.plan, M)); this.select(this.plan.subplans.length - 1); this.changed(); } });
    this.el = h('div', { class: 'workspace mp-ws' },
      h('div', { class: 'mp-head' }, h('label', {}, M.name + ' ', this.name), h('label', {}, M.notify + ' ', this.notify), h('span', { class: 'spacer' }), this.btnReload, this.btnSave), this.mail, this.problems,
      h('div', { class: 'mp-body' }, h('div', { class: 'mp-list' }, this.subs, h('div', { class: 'mp-add' }, this.btnAdd)), this.edit));
    if (planId) this.load(planId);
    else {
      const plan = { id: newId(), name: M.newName, subplans: [], notify: '' };
      plan.subplans.push(newSubplan(plan, M));
      this.show(plan);
      this.changed();
    }
  }

  get title() { return (this.plan?.name || t.mp.newName) + (this.dirty ? ' *' : '') + ` - ${this.serverName}`; }
  get label() { return this.serverName; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  focus() { this.name.focus({ preventScroll: true }); this.readOperators(); }
  execute() {}
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() { this.closed = true; }

  async call(name, data) { return this.place().call(name, data); }
  say(text, kind = '') { this.status = { text, kind }; this.onChange(this, 'status'); }

  async load(id) {
    this.lock(true);
    try {
      const plan = await this.call('plan.get', { id });
      if (this.closed) return;
      this.show(plan);
      this.say('');
    } catch (e) { this.say(e.message, 'error'); }
    this.lock(false);
  }

  // lock keeps the user from typing into a plan that is about to change.
  lock(on) {
    this.el.inert = on;
    this.btnSave.disabled = this.btnAdd.disabled = this.name.disabled = !this.plan;
    this.btnReload.disabled = !this.planId;
  }

  show(plan) {
    this.plan = plan;
    this.saved = JSON.stringify(plan);
    this.dirty = false;
    this.name.value = plan.name;
    this.showOperators();
    const list = plan.problems || [];
    this.problems.hidden = !list.length;
    this.problems.textContent = [t.mp.problems, ...list].join('\n');
    this.select(Math.min(this.at, plan.subplans.length - 1));
    this.lock(false);
    this.onChange(this, 'title');
  }

  // readOperators runs each time the tab is opened: one can be made in the
  // tree meanwhile.
  async readOperators() {
    try { this.operators = await this.call('operator.list', {}); } catch { return; } // the plan can be edited without them
    if (!this.closed) this.showOperators();
  }

  showOperators() {
    if (!this.plan) return;
    const M = t.mp, now = this.plan.notify, list = this.operators?.operators || [];
    const names = list.map((o) => [o.name, o.enabled ? o.name : M.off1(o.name)]);
    if (now && !list.some((o) => o.name === now)) names.push([now, now]);
    this.notify.replaceChildren(...[['', M.nobody], ...names].map(([value, text]) => h('option', { value, text })));
    this.notify.value = now;
    this.mailNote();
  }

  mailNote() {
    const why = this.plan.notify ? this.operators?.mail || [] : [];
    this.mail.hidden = !why.length;
    this.mail.textContent = [t.op.mail, ...why].join(' ');
  }

  changed() {
    this.dirty = !this.plan.rev || JSON.stringify(this.plan) !== this.saved;
    this.list();
    this.onChange(this, 'title');
    this.say(this.dirty ? t.mp.unsaved : '');
    this.runnable();
  }

  runnable() {
    if (!this.btnRun) return;
    this.btnRun.disabled = this.dirty;
    this.btnRun.title = this.dirty ? t.mp.runSave : t.mp.runTitle;
  }

  list() {
    const M = t.mp;
    this.subs.replaceChildren(...this.plan.subplans.map((s, i) => h('button', { class: 'mp-sub' + (s.enabled ? '' : ' off'), 'aria-pressed': String(i === this.at), onclick: () => this.select(i) },
      h('strong', { text: (s.name || '?') + (s.enabled ? '' : ` (${M.off})`) }), h('span', { text: scheduleText(s.schedule, M) }),
      h('span', { text: s.steps.map((x) => (x.kind === 'sql' ? x.sql.name : M.kindsOfStep[x.kind])).join(' → ') || '–' }))));
  }

  select(i) {
    this.at = i;
    this.list();
    const M = t.mp, sub = this.plan.subplans[i];
    this.btnRun = null;
    if (!sub) { this.edit.replaceChildren(); return; }
    const name = h('input', { type: 'text', id: 'mp-name', maxlength: '60', spellcheck: 'false', autocomplete: 'off', oninput: () => { sub.name = name.value.trim(); this.changed(); } });
    name.value = sub.name;
    const flag = (key) => {
      const c = checkBox(...M[key], sub[key]);
      c.box.addEventListener('change', () => { sub[key] = c.box.checked; this.changed(); });
      return c.label;
    };
    this.btnRun = h('button', { text: M.runNow, onclick: () => this.run(sub) });
    this.schedule = h('div', { class: 'mp-form' });
    this.steps = h('ol', { class: 'mp-steps' });
    this.edit.replaceChildren(
      h('div', { class: 'mp-form' }, h('label', { for: 'mp-name', text: M.subplanName }), name, this.btnRun, h('button', { text: M.removeSubplan, onclick: () => this.remove(i) }), flag('enabled'), flag('goOn')),
      h('h3', { text: M.schedule }), this.schedule, h('h3', { text: M.steps }), this.steps,
      h('div', { class: 'mp-add' }, h('span', { text: M.addStep }), Object.entries(M.kindsOfStep).map(([kind, text]) => h('button', { text, onclick: () => this.editStep(sub, kind) }))));
    this.showSchedule(sub);
    this.showSteps(sub);
    this.runnable();
  }

  showSchedule(sub) {
    const custom = JSON.parse(this.saved).subplans.some((x) => x.jobId && x.jobId === sub.jobId && x.schedule.kind === 'custom');
    scheduleForm(this.schedule, sub.schedule, custom, (s) => { sub.schedule = s; this.changed(); });
  }

  showSteps(sub) {
    const M = t.mp, n = sub.steps.length;
    const redo = () => { this.showSteps(sub); this.changed(); };
    const button = (text, label, disabled, onclick) => h('button', { text, title: label, 'aria-label': label, disabled, onclick });
    const move = (i, by) => () => { sub.steps.splice(i + by, 0, ...sub.steps.splice(i, 1)); redo(); };
    this.steps.replaceChildren(...sub.steps.map((s, i) => h('li', {},
      h('div', { class: 'what' }, h('strong', { text: `${i + 1}. ${s.kind === 'sql' ? s.sql.name : M.kindsOfStep[s.kind]}` }), h('span', { text: stepText(s, M, t.mt.sets, t.mt.backup.types) })),
      h('button', { text: M.edit, onclick: () => this.editStep(sub, s.kind, i) }), button('↑', M.up, i === 0, move(i, -1)), button('↓', M.down, i === n - 1, move(i, 1)),
      button('×', M.remove, false, () => { sub.steps.splice(i, 1); redo(); }))));
    if (!n) this.steps.append(h('li', { class: 'muted', text: M.noSteps }));
  }

  editStep(sub, kind, i = -1) {
    let place;
    try { place = this.place(); } catch { this.say(t.notConnected, 'error'); return; }
    dialogs[kind]({ ...place, step: {
      task: sub.steps[i],
      onSave: (task) => { if (i < 0) sub.steps.push(task); else sub.steps[i] = task; this.showSteps(sub); this.changed(); },
    } });
  }

  async remove(i) {
    const s = this.plan.subplans[i];
    if ((s.jobId || s.steps.length) && !await sure('remove', t.mp.confirmRemove(s.name), envOf(this.profile))) return;
    this.plan.subplans.splice(i, 1);
    this.select(Math.min(i, this.plan.subplans.length - 1));
    this.changed();
  }

  async save() {
    const M = t.mp, plan = this.plan;
    try {
      const { script } = await this.call('plan.script', { plan });
      const lost = plan.problems || [];
      let after;
      const { env, onScript } = this.place();
      const how = await scriptDialog({
        title: M.saveTitle(plan.name), text: [M.saveText(this.serverName), ...(lost.length ? ['', M.saveProblems, ...lost] : [])].join('\n'),
        script, okText: M.saveNow, env, danger: lost.length > 0, onScript,
        run: async () => { after = await this.call('plan.save', { plan, script }); },
      });
      if (how !== 'run' || this.closed) return;
      this.planId = after.id;
      this.show(after);
      this.say(M.saved);
      this.onSaved();
    } catch (e) { this.say(e.message, 'error'); }
  }

  async run(sub) {
    if (this.dirty || !await sure('run', t.mp.confirmRun(`${this.plan.name}.${sub.name}`, this.serverName), envOf(this.profile))) return;
    this.btnRun.disabled = true;
    try {
      const { onJob } = this.place();
      onJob(await this.call('plan.run', { id: sub.jobId, title: `${this.plan.name}.${sub.name}` }));
    } catch (e) { this.say(e.message, 'error'); }
    this.runnable();
  }
}
