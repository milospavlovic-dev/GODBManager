import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { PlanView, missingIndexScript } from './plan.js';

// PlanTab shows one execution plan without its query: from a .sqlplan file
// or from a cell of a result (sys.dm_exec_query_plan).
export class PlanTab {
  constructor({ id, profile, db, name, xml, file, onChange, onOpenScript, onShowXml }) {
    Object.assign(this, { id, profile, db, name, file });
    this.kind = 'plan';
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.onChange = onChange;
    const body = h('div', { class: 'tab-body plan-body active' });
    this.el = h('div', { class: 'workspace' }, body);
    this.plans = new PlanView(body, {
      onMissingIndex: (m) => onOpenScript(this, missingIndexScript(m, name)),
      onShowXml: (text, n) => onShowXml(this, text, n),
    });
    this.plans.add(xml, 0);
    this.status = this.plans.count ? { text: t.planStatements(this.plans.count), kind: '' } : { text: t.planNone, kind: 'error' };
  }

  get title() { return this.name; }
  get label() { return t.executionPlan; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  focus() {
    this.plans.flush(); // sizes are known only when it can be seen
    this.plans.list.focus({ preventScroll: true });
  }
  execute() {}
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() { this.plans.dispose(); }
}
