import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { LiveTable } from '../activity/table.js';
import { aboutTime, kb, notRead, stuckOnes } from './model.js';

const EVERY = 5000;

// AvailabilityTab is the dashboard of an availability group (ADR-0024).
export class AvailabilityTab {
  constructor({ id, profile, group, serverName, call, onChange, onFailover, onRescue, onRead, onProps }) {
    Object.assign(this, { id, profile, group, serverName, call, onChange, onRead });
    const A = t.ag;
    this.kind = 'availability';
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.status = { text: '', kind: '' };
    this.facts = h('dl', { class: 'ag-facts' });
    this.notice = h('div', { class: 'ag-notice', hidden: true });
    this.news = h('div', { class: 'ag-notice', role: 'status', hidden: true });
    this.back = h('div', { class: 'ag-notice', hidden: true });
    this.since = new Map();
    this.care = { local: false, repair: false, events: [], trouble: '' };
    this.auto = h('input', { type: 'checkbox', onchange: () => this.setAuto() });
    this.autoRow = h('label', { class: 'gs-check ag-auto', hidden: true, title: t.ag.autoTitle }, this.auto, t.ag.auto);
    this.autoNote = h('span', { class: 'ag-auto-note' });
    this.problems = h('ul', { class: 'ag-problems', role: 'alert', hidden: true });
    const col = (name, get, more = {}) => ({ name, get, ...more });
    const unknown = (f) => (x) => (x.known ? f(x) : A.unknown);
    const state = (x) => (!x.known ? '' : x.health ? 'ag-' + x.health : '');
    this.replicas = new LiveTable([
      col(A.server, (r) => r.name), col(A.role, (r) => (r.known || r.role ? A.roles[r.role] || r.role : A.unknown), { cls: (r) => (r.role === 'primary' ? 'am-head' : '') }),
      col(A.connected, (r) => (r.down ? A.downs[r.down] : r.known ? (r.connected ? A.yes : A.no) : A.unknown), { cls: (r) => (r.down || (r.known && !r.connected) ? 'am-bad' : '') }),
      col(A.health, (r) => (r.known || r.health ? A.healths[r.health] || '' : A.unknown), { cls: (r) => (r.health ? 'ag-' + r.health : '') }),
      col(A.mode, (r) => (r.sync ? A.sync : A.async), { title: A.modeTitle }), col(A.failover, (r) => (this.byCluster ? A.byCluster : r.automatic ? A.automatic : A.manual)),
      col(A.read, (r) => A.reads[r.read] || r.read, { title: A.readTitle }), col(A.priority, (r) => r.priority, { num: true, title: A.priorityTitle }),
    ], { label: A.replicas, key: (r) => r.name, fixed: true, rowClass: (r) => (r.down ? 'ag-down' : '') });
    const old = (text, d) => (text && d.stale ? A.stale(text) : text);
    this.copies = new LiveTable([
      col(A.database, (d) => d.database), col(A.server, (d) => d.replica, { cls: (d) => (d.primary ? 'am-head' : '') }),
      col(A.state, unknown((d) => (d.suspended ? A.paused : d.primary ? A.roles.primary : A.states[d.state] || d.state)), { cls: state }),
      col(A.ready, (d) => (!d.known || d.primary ? '' : d.ready && !d.stale ? A.yes : A.no), { title: A.readyTitle }),
      col(A.behind, (d) => (d.known && !d.primary ? d.behindMs : null), { num: true, title: A.behindTitle, show: (v, d) => old(v === null ? '' : v === 0 ? '0' : aboutTime(v), d) }),
      col(A.send, (d) => d.sendKB, { num: true, title: A.sendTitle, show: (v, d) => old(v === null ? '' : kb(v), d) }),
      col(A.redo, (d) => d.redoKB, { num: true, title: A.redoTitle, show: (v, d) => old(v === null ? '' : kb(v), d) }),
      col(A.recovery, (d) => (d.redoKB === null ? null : d.redoKB === 0 ? 0 : d.redoRate ? d.redoKB / d.redoRate * 1000 : null), { num: true, title: A.recoveryTitle, show: (v, d) => old(v === null ? '' : v === 0 ? '0' : aboutTime(v), d) }),
      col(A.commit, (d) => d.commit),
    ], { label: A.databases, key: (d) => d.database + '\n' + d.replica, fixed: true, empty: A.none, rowClass: (d) => (this.away?.has(d.replica) ? 'ag-down' : '') });
    this.changes = new LiveTable([col(A.when, (c) => c.at), col(A.server, (c) => c.server)], { label: A.past, key: (c) => c.at + c.server, fixed: true });
    this.el = h('div', { class: 'workspace ag-ws' },
      h('div', { class: 'dg-bar' }, h('strong', { text: group }), h('span', { class: 'spacer' }), this.btnFail = h('button', { text: t.fo.menu, disabled: true, onclick: () => (this.headless ? onRescue('force', this.gid, '') : onFailover(this.primary)) }),
        this.btnRejoin = h('button', { class: 'danger', hidden: true, onclick: () => onRescue('rejoin', this.gid, this.old) }),
        this.btnRepair = h('button', { class: 'danger', hidden: true, title: t.fo.repair.text, onclick: () => onRescue('repair', this.gid, this.stuck) }), this.btnProps = h('button', { text: t.agp.menu, disabled: true, onclick: async () => {
          try { await onProps(this.primary); } catch (e) { this.status = { text: e.message, kind: 'error' }; this.onChange(this, 'status'); }
        } }),
        h('button', { text: t.refresh, onclick: () => { this.known = ''; this.poll(); } }), this.autoRow, this.autoNote),
      this.facts, this.news, this.notice, this.back, this.problems, h('h3', { text: A.replicas }), this.replicas.el, h('h3', { text: A.databases }), this.copies.el,
      this.past = h('div', { hidden: true }, h('h3', { text: A.past }), this.changes.el, this.pastNote = h('p', { class: 'ag-past-note', hidden: true })));
    this.onSeen = () => { if (!document.hidden) this.wake(); };
    document.addEventListener('visibilitychange', this.onSeen);
    this.poll();
  }

  get title() { return `${this.group} - ${this.serverName}`; }
  get label() { return t.ag.dashboard; }
  get canPlan() { return false; }
  get seen() { return !this.closed && !document.hidden && (!this.el.isConnected || this.el.classList.contains('active')); }
  elapsedMs() { return 0; }
  focus() { this.replicas.el.focus({ preventScroll: true }); this.wake(); }
  execute() {}
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() { this.closed = true; clearTimeout(this.timer); document.removeEventListener('visibilitychange', this.onSeen); }

  // wake goes on after the tab was hidden.
  wake() {
    if (this.asking || this.closed) return;
    clearTimeout(this.timer);
    const left = EVERY - (Date.now() - (this.read || 0));
    if (left <= 0) this.poll(); else this.timer = setTimeout(() => { if (this.seen) this.poll(); }, left);
  }

  async poll() {
    clearTimeout(this.timer);
    if (this.asking || this.closed) return;
    this.asking = true;
    try {
      const g = await this.call('ag.get', { group: this.group, id: this.gid || '' });
      if (this.closed) return;
      this.show(g);
      if (Date.now() - (this.cared || 0) > 14000) this.readCare();
      this.onRead();
      this.at = new Date();
      this.status = { text: t.ag.readAt(this.at.toLocaleTimeString('en-GB')), kind: '' };
    } catch (e) {
      if (this.closed) return;
      this.el.classList.add('ag-old');
      this.status = { text: this.at ? t.ag.notRead(e.message, this.at.toLocaleTimeString('en-GB')) : e.message, kind: 'error' };
    }
    this.read = Date.now();
    this.asking = false;
    this.onChange(this, 'status');
    if (this.seen) this.timer = setTimeout(() => { if (this.seen) this.poll(); }, EVERY);
  }

  // readCare asks what GODBManager does for the group by itself.
  async readCare() {
    this.cared = Date.now();
    try { this.care = await this.call('ag.care', { group: this.group }); } catch { return; }
    if (this.closed) return;
    this.autoRow.hidden = this.wsfc || !this.care.local;
    if (!this.setting) this.auto.checked = this.care.repair;
    const last = this.care.events[0];
    this.autoNote.textContent = last ? (last.error ? t.ag.autoFailed : t.ag.autoDone)(last.server, last.at) : '';
    this.autoNote.title = this.care.events.map((e) => `${e.at} ${e.server} ${e.error}`).join('\n');
  }

  async setAuto() {
    const on = this.auto.checked;
    this.setting = this.auto.disabled = true;
    try {
      await this.call('ag.care-repair', { group: this.group, on });
      this.status = { text: on ? t.ag.autoOn : t.ag.autoOff, kind: '' };
    } catch (e) {
      this.auto.checked = !on;
      this.status = { text: e.message, kind: 'error' };
    }
    this.setting = this.auto.disabled = false;
    this.onChange(this, 'status');
    this.readCare();
  }

  // history reads who was the primary and since when. The error log is not
  // read with each poll, only when the primary is another one or when other
  // servers answer: each knows only when it became the primary itself.
  async history(primary, known, replicas) {
    this.known = known;
    this.sinceText = '';
    try {
      const { changes: all, read, failback } = await this.call('ag.history', { group: this.group, id: this.gid });
      if (this.closed || this.known !== known) return;
      const last = all.find((c) => c.server === primary);
      this.sinceText = last ? last.at : '';
      if (this.sinceEl) this.sinceEl.textContent = this.sinceText || t.ag.unknown;
      this.past.hidden = !all.length;
      this.changes.set(all);
      const missing = notRead(replicas, read);
      this.pastNote.hidden = !missing.length;
      this.pastNote.textContent = missing.length ? t.ag.pastWithout(missing.join(', ')) : '';
      this.back.hidden = !failback;
      this.back.textContent = failback ? t.ag.failback(this.group) : '';
    } catch (e) {
      if (this.sinceEl) this.sinceEl.title = e.message;
      // A server that has just taken over can be too busy; ask again later.
      setTimeout(() => { if (this.known === known) this.known = ''; }, 15000);
    }
  }

  show(g) {
    const A = t.ag;
    this.el.classList.remove('ag-old');
    const fact = (name, value, cls = null) => [h('dt', { text: name }), h('dd', { class: cls, text: value })];
    this.facts.replaceChildren(...fact(A.primary, g.primary || A.unknown), ...fact(A.health, A.healths[g.health] || A.unknown, g.health ? 'ag-' + g.health : null),
      ...fact(A.since, this.sinceText || A.unknown),
      ...fact(A.cluster, A.clusters[g.cluster] || g.cluster),
      ...(g.cluster === 'none' ? [] : fact(A.next, !g.whole ? A.unknown : g.next.join(', ') || A.nobody, g.whole ? (g.next.length ? 'ag-healthy' : 'ag-bad') : null)), ...fact(A.backups, A.backupOn[g.backup] || g.backup), ...fact(A.required, A.secondaries(g.required)));
    this.sinceEl = this.facts.children[5];
    this.sinceEl.title = A.sinceTitle;
    if (g.cluster !== 'none') this.facts.children[9].title = A.nextTitle[g.cluster] || '';
    const half = !g.whole && !g.headless && g.role === 'secondary';
    if (g.whole && this.primary && this.primary !== g.primary) {
      this.news.hidden = false;
      this.news.textContent = A.took(g.primary, this.primary, new Date().toLocaleTimeString('en-GB'));
    }
    // Without a primary the last one is remembered, to say who took over.
    if (g.whole || !this.primary) this.primary = g.primary;
    this.gid = g.id;
    const known = [g.primary, ...g.asked || []].join();
    if (g.whole && this.known !== known) this.history(g.primary, known, g.replicas);
    const late = g.whole ? stuckOnes(this.since, g.replicas, Date.now()) : [];
    this.stuck = late[0] || '';
    this.wsfc = g.cluster === 'wsfc'; // Windows gives the roles, nothing to repair from here
    this.autoRow.hidden = this.wsfc || !this.care.local;
    this.btnRepair.hidden = !this.stuck || this.wsfc;
    this.btnRepair.textContent = t.fo.repair.menu(this.stuck);
    const problems = [...g.problems, ...late.map(this.wsfc ? A.stuckWsfc : this.care.repair ? A.stuckAuto : A.stuck), ...(this.care.repair && this.care.trouble ? [A.autoTrouble(this.care.trouble)] : [])];
    this.headless = g.headless;
    this.old = g.old;
    this.away = new Set(g.replicas.filter((r) => r.down).map((r) => r.name));
    const chooses = g.headless && g.cluster === 'external'; // Pacemaker does, not the user
    this.btnFail.disabled = !g.whole && !g.headless || chooses;
    this.btnProps.disabled = !g.whole;
    this.btnFail.classList.toggle('danger', g.headless && !chooses);
    this.btnFail.title = chooses ? t.fo.chooses : this.btnFail.disabled ? t.fo.fromPrimary : '';
    this.btnRejoin.hidden = !g.old;
    this.btnRejoin.textContent = t.fo.rejoin.menu(g.old);
    this.notice.hidden = !half;
    this.notice.textContent = half ? A.fromSecondary(g.server, g.primary) : '';
    this.problems.hidden = !problems.length;
    this.problems.replaceChildren(...problems.map((x) => h('li', { text: x })));
    this.byCluster = g.cluster === 'external';
    this.replicas.set(g.replicas);
    this.copies.set(g.copies);
  }
}
