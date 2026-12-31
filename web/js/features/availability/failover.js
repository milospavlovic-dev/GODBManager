import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { clusterDialog } from './cluster.js';
import { onEscape } from '../../ui/escape.js';

// failoverDialog changes the roles in an availability group (ADR-0024):
//   plan    a failover without loss of data
//   force   one without the old primary, which can lose data
//   rejoin  the old primary (target) follows the new one
//   delete  the group goes (target is its own name); save also deletes the
//           copies on the secondaries
//   repair  a secondary (target) that receives nothing is told its role again
// In a group of Pacemaker the plan is a script for a shell there, to copy.
// The server writes the steps and does them; here they are chosen, shown and
// followed. id is that of the group. See taskDialog for env and call.
export function failoverDialog({ mode = 'plan', group, id = '', only = '', env, call, onDone }) {
  const F = { ...t.fo, ...t.fo[mode] };
  const name = { plan: 'ag.failover', force: 'ag.force', rejoin: 'ag.rejoin', repair: 'ag.repair', delete: 'ag.delete' }[mode];
  const named = mode === 'force' || mode === 'rejoin' || mode === 'delete';
  let plan = null, asked = 0, busy = false, over = false;
  const target = h('select', { id: 'fo-target' });
  const why = h('ul', { class: 'fo-why' }), warn = h('div', { class: 'rs-warn' });
  const steps = h('ol', { class: 'fo-steps' });
  const preview = h('pre', { class: 'dg-script mt-script', tabindex: '0', 'aria-label': t.mt.script });
  const status = h('div', { class: 'form-status', role: 'status' });
  const save = h('input', { type: 'checkbox', id: 'fo-save' });
  save.checked = mode !== 'delete'; // there it deletes, so it is asked for
  // The name of the server is typed when data can be lost.
  const typed = h('input', { type: 'text', id: 'fo-type', autocomplete: 'off', spellcheck: 'false' });
  const typeText = h('span'), typeRow = h('label', { class: 'ask-type', hidden: !named }, typeText, typed);
  const allow = () => { btnRun.disabled = !plan || busy || ((named || plan.risk) && typed.value.trim().toLowerCase() !== target.value.toLowerCase()); };
  const args = (x) => ({ group, id, target: x, save: save.checked });
  const btnRun = h('button', { class: 'danger', text: F.run, disabled: true, onclick: run });
  const btnCopy = h('button', { text: t.copyScript, disabled: true, onclick: () => copyText(preview.textContent).catch(() => fail(t.noClipboard)) });
  const btnCancel = h('button', { text: t.cancel, onclick: () => close() });
  // How GODBManager gets to Pacemaker, for a failover with one click.
  const btnAccess = h('button', { text: t.clu.menu, hidden: true, onclick: () => clusterDialog({ group, env, call, onDone: () => load(target.value) }) });
  const title = F.title(group), stepsHead = h('h3', { text: F.steps });
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: F.text }), h('div', { class: 'mt-form' }, h('label', { for: 'fo-target', text: F.target }), target,
      mode === 'rejoin' || mode === 'delete' ? h('label', { class: 'gs-check', title: F.saveTitle }, save, F.save) : null),
      why, warn, stepsHead, steps, h('h3', { text: t.mt.script }), preview, typeRow), status,
    h('div', { class: 'dialog-buttons' }, btnCopy, btnAccess, h('span', { class: 'spacer' }), btnRun, btnCancel));

  function close() { if (busy) return; asked = -1e9; dlg.close(); dlg.remove(); }
  function say(text, kind = '') { status.className = 'form-status ' + kind; status.textContent = text; }
  const fail = (text) => say(text, 'error');
  const mark = (done) => [...steps.children].forEach((li, i) => { li.className = i < done ? 'done' : i === done ? 'now' : ''; });

  async function load(to) {
    const n = ++asked;
    plan = null;
    btnRun.disabled = btnCopy.disabled = true;
    try {
      const x = await call(mode === 'plan' ? 'ag.failover-plan' : `${name}-plan`, args(to));
      if (n !== asked) return;
      if (!to) {
        const ready = x.targets.filter((s) => !s.why);
        target.replaceChildren(...ready.map((s) => h('option', { value: s.name, text: s.name })));
        target.disabled = !ready.length;
        why.replaceChildren(...x.targets.filter((s) => s.why || s.note).map((s) => h('li', { text: s.why ? F.not(s.name, s.why) : `${s.name} ${s.note}.` })));
        if (ready.length) load(ready[0].name); else fail(F.nobody);
        if (!ready.length) warn.replaceChildren(...x.warnings.map((w) => h('div', { class: 'warn', text: w })));
        return;
      }
      plan = x;
    } catch (e) {
      if (n !== asked) return;
      steps.replaceChildren();
      preview.textContent = '';
      fail(e.message);
      return;
    }
    say('');
    warn.replaceChildren(...plan.warnings.map((w) => h('div', { class: 'warn', text: w })));
    steps.replaceChildren(...plan.steps.map((s) => h('li', {}, h('strong', { text: s.server }), ` ${s.text}`)));
    preview.textContent = plan.script;
    btnRun.hidden = steps.hidden = stepsHead.hidden = plan.byHand;
    btnAccess.hidden = !plan.cluster;
    if (plan.byHand) say(F.byHand);
    btnCopy.disabled = false;
    // Also when another server is away: that is not a moment for a quick click.
    typeRow.hidden = plan.byHand || !(named || plan.risk);
    typeText.textContent = (plan.risk ? t.fo.riskType : F.type)?.(target.value) || '';
    allow();
  }

  async function run() {
    if (busy || over || !plan || btnRun.disabled) return;
    busy = true;
    target.disabled = save.disabled = typed.disabled = btnRun.disabled = btnCancel.disabled = true;
    btnAccess.disabled = true;
    say(plan.cluster ? F.asking : F.running);
    mark(0);
    try {
      const r = await call(name, { ...args(target.value), script: plan.script, confirm: typed.value }, mark);
      mark(plan.steps.length);
      r.failed.forEach((i) => { steps.children[i].className = 'failed'; });
      if (r.left.length) {
        preview.textContent = r.left.join('\n\n');
        fail(F.left(r.primary, target.value));
      } else say(F.done(r.primary, target.value), 'ok');
      onDone?.(r.primary);
    } catch (e) {
      fail(e.message);
      onDone?.('');
    }
    // What it did is to be read; a new failover starts from a new dialog.
    over = true;
    busy = false;
    btnRun.hidden = btnAccess.hidden = true;
    btnCancel.disabled = false;
    btnCancel.textContent = t.close;
    btnCancel.focus();
  }

  onEscape(dlg, close);
  target.addEventListener('change', () => { typed.value = ''; load(target.value); });
  save.addEventListener('change', () => load(target.value));
  typed.addEventListener('input', allow);
  typed.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); run(); } });
  document.body.append(dlg);
  dlg.showModal();
  btnCancel.focus();
  if (only) { target.append(h('option', { value: only, text: only })); target.disabled = true; }
  load(only);
}
