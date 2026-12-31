import { h } from '../../core/dom.js';
import { copyText } from '../../core/clipboard.js';
import { envOf } from '../../core/env.js';
import { openMenu } from '../../ui/menu.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { blockTree, duration, fileRates, loadRates, restarted, waitRates } from './model.js';
import { Spark } from './spark.js';
import { LiveTable } from './table.js';
import { splitter } from '../../ui/splitter.js';

const SPAN = 10 * 60 * 1000; // of the charts
const INTERVALS = [1, 2, 5, 10, 30, 60, 0]; // seconds, 0 is paused
const INTERVAL_KEY = 'godbm.activity.interval';

const int = (n) => Math.round(n).toLocaleString('en-US');
const dec = (n) => n.toLocaleString('en-US', { minimumFractionDigits: 1, maximumFractionDigits: 1 });
const ms = (v) => (v === null ? '' : dec(v));
const mb = (v) => dec(v / 1048576);
const time = (v) => (v ? duration(v) : '');

// ActivityTab is Activity Monitor: what the server is doing now. The server
// sends counters; rates come from two snapshots (model.js). It asks only
// while it can be seen. call(name, data) runs an explorer call.
export class ActivityTab {
  constructor({ id, profile, serverName, caps, call, onChange, onScript, onOpenValue }) {
    Object.assign(this, { id, profile, serverName, call, onChange, onScript, onOpenValue });
    this.kind = 'activity';
    this.canKill = !!caps?.features?.kill;
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.db = null;
    this.status = { text: t.amLoading, kind: '' };
    this.now = this.before = this.base = null; // snapshots; base is where "since reset" starts
    this.points = [];

    this.sparks = {
      cpu: new Spark({ name: t.amCpu, title: t.amCpuTitle, fmt: (v) => `${dec(v)}%`, max: 100 }),
      waiting: new Spark({ name: t.amWaiting, title: t.amWaitingTitle, fmt: int, floor: 4 }),
      io: new Spark({ name: t.amIO, title: t.amIOTitle, fmt: (v) => `${dec(v)} MB/s` }),
      requests: new Spark({ name: t.amRequests, title: t.amRequestsTitle, fmt: (v) => `${dec(v)}/s`, floor: 5 }),
    };
    this.build();
    this.timer = 0;
    this.onSeen = () => { if (!document.hidden) this.wake(); };
    document.addEventListener('visibilitychange', this.onSeen);
    this.poll();
  }

  build() {
    const saved = Number(localStorage.getItem(INTERVAL_KEY) ?? 5);
    this.interval = INTERVALS.includes(saved) ? saved : 5;
    const every = h('select', { 'aria-label': t.amInterval, title: t.amInterval }, INTERVALS.map((s) => h('option', { value: s, text: t.amEvery(s), selected: s === this.interval })));
    every.addEventListener('change', () => { this.interval = Number(every.value); localStorage.setItem(INTERVAL_KEY, every.value); this.schedule(); });
    this.search = h('input', { type: 'search', class: 'am-filter', placeholder: t.amFilter, 'aria-label': t.amFilter });
    this.search.addEventListener('input', () => Object.values(this.tables).forEach((tb) => tb.filter(this.search.value)));
    this.only = h('select', { 'aria-label': t.amShow, title: t.amShow }, Object.entries(t.amOnly).map(([v, text]) => h('option', { value: v, text })));
    this.only.addEventListener('change', () => this.render());
    this.since = h('select', { 'aria-label': t.amSince, title: t.amSince }, Object.entries(t.amSinces).map(([v, text]) => h('option', { value: v, text })));
    this.since.addEventListener('change', () => this.render());
    this.btnReset = h('button', { text: t.amReset, title: t.amResetTitle, onclick: () => { this.base = this.now; this.since.value = 'reset'; this.render(); } });
    this.order = h('select', { 'aria-label': t.amOrder, title: t.amOrder }, Object.entries(t.amOrders).map(([v, text]) => h('option', { value: v, text })));
    this.average = h('select', { 'aria-label': t.amTotals, title: t.amTotals }, h('option', { value: '', text: t.amTotal }), h('option', { value: '1', text: t.amAverage }));
    this.order.addEventListener('change', () => this.loadTop());
    this.average.addEventListener('change', () => this.loadTop());
    this.notice = h('div', { class: 'dg-notice error', hidden: true, role: 'alert' });

    this.buildTables();
    this.pages = { processes: t.amProcesses, blocking: t.amBlocking, waits: t.amWaits, files: t.amFiles, top: t.amTop };
    this.tabButtons = Object.fromEntries(Object.entries(this.pages).map(([k, text]) => [k, h('button', { role: 'tab', text, onclick: () => this.show(k) })]));
    // What each page has in the bar.
    this.parts = { processes: [this.only], blocking: [], waits: [this.since, this.btnReset], files: [this.since, this.btnReset], top: [this.order, this.average] };

    this.detail = h('div', { class: 'am-detail', hidden: true });
    const body = h('div', { class: 'am-body' }, Object.values(this.tables).map((x) => x.el));
    this.split = splitter({ pane: this.detail, other: body, key: 'godbm.split.activity', label: t.splitter });
    this.split.hidden = true;
    this.el = h('div', { class: 'workspace activity-ws' },
      h('div', { class: 'dg-bar' }, every, h('button', { text: t.refresh, title: t.amRefreshTitle, onclick: () => { this.poll(); if (this.page === 'top') this.loadTop(); } }),
        h('span', { class: 'sep' }), this.search, this.only, this.since, this.btnReset, this.order, this.average),
      this.notice,
      h('div', { class: 'am-overview' }, Object.values(this.sparks).map((s) => s.el)),
      h('div', { class: 'tabs', role: 'tablist' }, Object.values(this.tabButtons)),
      body, this.split, this.detail);
    this.show('processes');
  }

  buildTables() {
    const col = (name, get, more = {}) => ({ name, get, ...more });
    const num = (name, get, show = int, more = {}) => ({ name, get, show, num: true, ...more });
    const key = (s) => `${s.id}/${s.start}`;
    const S = t.amCols;
    const sessions = {
      key, onSelect: (s) => this.openDetail(s), onMenu: (s, x, y) => this.menu(s, x, y),
    };
    const process = [
      num(S.session, (s) => s.id, String), col(S.login, (s) => s.login), col(S.database, (s) => s.database),
      col(S.state, (s) => s.state + (s.percent ? ` ${s.percent}%` : '')), col(S.command, (s) => s.command),
      num(S.elapsed, (s) => s.elapsedMs, duration, { title: S.elapsedTitle }),
      num(S.blockedBy, (s) => s.blockedBy || 0, (v) => (v ? String(v) : ''), { cls: (s) => (s.blockedBy ? 'am-bad' : '') }),
      num(S.victims, (s) => this.victims?.get(s.id) || 0, (v) => (v ? int(v) : ''), { title: S.victimsTitle, cls: (s) => (this.victims?.get(s.id) ? 'am-bad' : '') }),
      col(S.waitType, (s) => s.waitType), num(S.waitTime, (s) => s.waitMs, time),
      num(S.openTran, (s) => s.openTran, (v) => (v ? String(v) : ''), { title: S.openTranTitle }),
      num(S.cpu, (s) => s.cpuMs), num(S.reads, (s) => s.reads), num(S.writes, (s) => s.writes), num(S.memory, (s) => s.memoryKB),
      col(S.host, (s) => s.host), col(S.app, (s) => s.app), col(S.statement, (s) => s.statement, { wide: true }), col(S.waitFor, (s) => s.waitFor, { wide: true }),
    ];
    // A row of the tree is { s, id, depth, victims }.
    const of = (f, none = '') => (r) => (r.s ? f(r.s) : none);
    const head = (r) => (r.depth ? '' : 'am-head');
    const blocking = [
      col(S.session, (r) => r.id, { indent: (r) => r.depth, show: (v, r) => (r.depth ? '└ ' : '') + v, cls: head }),
      num(S.victims, (r) => r.victims, (v) => (v ? int(v) : ''), { title: S.victimsTitle }),
      num(S.waitTime, of((s) => s.waitMs, 0), time), col(S.waitType, of((s) => s.waitType)),
      col(S.state, of((s) => (s.active ? s.state : `${s.state} ${t.amIdle(duration(s.elapsedMs))}`), t.amUnknownBlocker)),
      num(S.openTran, of((s) => s.openTran, 0), (v) => (v ? String(v) : ''), { title: S.openTranTitle }),
      col(S.login, of((s) => s.login)), col(S.database, of((s) => s.database)), col(S.host, of((s) => s.host)), col(S.app, of((s) => s.app)),
      col(S.statement, of((s) => s.statement), { wide: true }), col(S.waitFor, of((s) => s.waitFor), { wide: true }),
    ];
    const waits = [
      col(S.waitType, (w) => w.type), num(S.waitTime, (w) => w.waitMs, duration), num(S.share, (w) => w.share, (v) => dec(v) + '%'),
      num(S.tasks, (w) => w.tasks), num(S.avgWait, (w) => w.average, dec), num(S.signal, (w) => w.signalMs, duration, { title: S.signalTitle }),
    ];
    const files = [
      col(S.database, (f) => f.database), col(S.file, (f) => f.name), col(S.kind, (f) => (f.log ? t.amLog : t.amData)),
      num(S.readRate, (f) => f.readRate, mb), num(S.writeRate, (f) => f.writeRate, mb),
      num(S.readMs, (f) => f.readMs, ms, { title: S.latencyTitle }), num(S.writeMs, (f) => f.writeMs, ms, { title: S.latencyTitle }),
      num(S.size, (f) => f.sizeBytes, mb), col(S.path, (f) => f.path, { wide: true }),
    ];
    const per = (f) => (q) => f(q) / (this.average.value ? q.count : 1);
    const top = [
      col(S.statement, (q) => q.text, { wide: true }), col(S.database, (q) => q.database), num(S.executions, (q) => q.count),
      num(S.cpu, per((q) => q.cpuMs), dec), num(S.duration, per((q) => q.durationMs), dec), num(S.reads, per((q) => q.reads)), num(S.writes, per((q) => q.writes)),
      num(S.plans, (q) => q.plans, int, { title: S.plansTitle }), col(S.last, (q) => q.last),
    ];
    this.tables = {
      processes: new LiveTable(process, { ...sessions, label: t.amProcesses, sort: { c: 0, down: false }, empty: t.amNoSessions, rowClass: (s) => (s.active ? '' : 'am-idle') }),
      blocking: new LiveTable(blocking, {
        label: t.amBlocking, fixed: true, empty: t.amNoBlocking, key: (r) => (r.s ? key(r.s) : String(r.id)),
        onSelect: (r) => this.openDetail(r?.s || null), onMenu: (r, x, y) => { if (r.s) this.menu(r.s, x, y); },
      }),
      waits: new LiveTable(waits, { label: t.amWaits, key: (w) => w.type, sort: { c: 1, down: true }, empty: t.amNoWaits }),
      files: new LiveTable(files, { label: t.amFiles, key: (f) => f.database + '/' + f.id, sort: { c: 3, down: true } }),
      top: new LiveTable(top, { label: t.amTop, key: (q) => q.plan, fixed: true, empty: t.amNoTop,
        onOpen: (q) => this.cachedPlan(q), onMenu: (q, x, y) => this.topMenu(q, x, y) }),
    };
  }

  get title() { return `${t.activityMonitor} - ${this.serverName}`; }
  get label() { return t.activityMonitor; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  focus() { this.tables[this.page].el.focus({ preventScroll: true }); this.wake(); }
  execute() {} // F5 runs queries only
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() {
    this.closed = true;
    clearTimeout(this.timer);
    document.removeEventListener('visibilitychange', this.onSeen);
  }

  show(page) {
    this.page = page;
    for (const k of Object.keys(this.pages)) {
      this.tabButtons[k].setAttribute('aria-selected', String(k === page));
      this.tables[k].el.hidden = k !== page;
    }
    for (const el of new Set(Object.values(this.parts).flat())) el.hidden = !this.parts[page].includes(el);
    this.openDetail(null);
    this.render();
    if (page === 'top' && !this.topLoaded) this.loadTop();
  }

  // ---- snapshots ----

  get seen() { return !this.closed && !document.hidden && (!this.el.isConnected || this.el.classList.contains('active')); }

  schedule() {
    clearTimeout(this.timer);
    if (this.interval && !this.closed) this.timer = setTimeout(() => { if (this.seen) this.poll(); }, this.interval * 1000);
  }

  // wake goes on after the tab was hidden.
  wake() { if (this.interval && !this.asking && this.seen && Date.now() - (this.asked || 0) >= this.interval * 1000) this.poll(); }

  async poll() {
    if (this.asking) return;
    this.asking = true;
    this.asked = Date.now();
    clearTimeout(this.timer);
    try {
      const now = await this.call('activity.snapshot');
      if (this.now && restarted(now, this.now)) this.now = this.base = null;
      this.before = this.now;
      this.now = now;
      this.base ??= now;
      const rates = loadRates(now, this.before);
      if (rates) this.points.push({ at: Date.now(), ...rates });
      this.points = this.points.filter((p) => p.at > Date.now() - SPAN);
      this.setStatus(t.amUpdated(new Date().toLocaleTimeString('en-GB')));
      this.notice.hidden = true;
      this.render();
    } catch (e) {
      this.setStatus(e.message, 'error');
      this.notice.textContent = e.message;
      this.notice.hidden = false;
    }
    this.asking = false;
    this.schedule();
  }

  setStatus(text, kind = '') { this.status = { text, kind }; if (!this.closed) this.onChange(this, 'status'); }

  render() {
    if (!this.now) return;
    const gap = Math.max(5000, this.interval * 2500);
    for (const [k, s] of Object.entries(this.sparks)) s.draw(this.points.map((p) => ({ at: p.at, v: p[k] })), SPAN, gap);
    const all = this.now.sessions;
    const tree = blockTree(all);
    this.victims = new Map(tree.map((r) => [r.id, r.victims]));
    const blocked = tree.filter((r) => r.s?.blockedBy).length;
    this.tabButtons.blocking.textContent = t.amBlocking + (blocked ? ` (${blocked})` : '');
    this.tabButtons.blocking.classList.toggle('am-bad', blocked > 0);
    this.totalRows = all.length;
    const from = { now: this.before, reset: this.base === this.now ? this.before : this.base, start: null }[this.since.value];
    switch (this.page) {
      case 'processes': {
        const only = { all: () => true, active: (s) => s.active, tran: (s) => s.openTran > 0 }[this.only.value];
        this.tables.processes.set(all.filter((s) => only(s) || this.victims.has(s.id)));
        break;
      }
      case 'blocking': this.tables.blocking.set(tree); break;
      // The first snapshot has nothing to compare with.
      case 'waits': this.tables.waits.set(from || this.since.value === 'start' ? waitRates(this.now, from) : []); break;
      case 'files': this.tables.files.set(from || this.since.value === 'start' ? fileRates(this.now, from)
        : this.now.files.map((f) => ({ ...f, readRate: 0, writeRate: 0, readMs: null, writeMs: null }))); break;
    }
    if (this.shown) this.markEnded(!all.some((s) => s.id === this.shown.id && s.start === this.shown.start));
  }

  // ---- expensive queries ----

  async loadTop() {
    this.topLoaded = true;
    const n = this.topAsk = (this.topAsk || 0) + 1;
    this.tables.top.empty = t.amLoading;
    this.tables.top.draw();
    try {
      const list = await this.call('activity.top', { order: this.order.value, average: !!this.average.value });
      if (n !== this.topAsk) return;
      this.tables.top.empty = t.amNoTop;
      this.tables.top.set(list);
    } catch (e) {
      if (n !== this.topAsk) return;
      this.topLoaded = false;
      this.tables.top.empty = e.message;
      this.tables.top.set([]);
    }
  }

  topMenu(q, x, y) {
    openMenu([[t.amShowPlan, () => this.cachedPlan(q)], [t.amEditQuery, () => this.onScript(this.profile, q.text)], [t.amCopyQuery, () => copyText(q.text).catch(() => {})]],
      x, y, () => this.focus());
  }

  async cachedPlan(q) {
    try {
      const { plan } = await this.call('activity.plan', { key: q.plan });
      if (!plan) throw new Error(t.amPlanGone);
      this.onOpenValue(this, { name: t.executionPlan, text: plan, plan: true });
    } catch (e) { this.setStatus(e.message, 'error'); }
  }

  // ---- one session ----

  menu(s, x, y) {
    openMenu([
      [t.amShowPlan, s.active ? () => this.sessionPlan(s) : null],
      [t.amEditQuery, () => this.sessionText(s).then((d) => this.onScript(this.profile, d.text)).catch((e) => this.setStatus(e.message, 'error'))],
      null, [t.amKill, this.canKill && s.user ? () => this.kill(s) : null],
    ], x, y, () => this.focus());
  }

  sessionText(s, withPlan = false) { return this.call('activity.session', { id: s.id, start: s.start, withPlan }); }

  async sessionPlan(s) {
    try {
      const d = await this.sessionText(s, true);
      if (!d.plan) throw new Error(t.amNoPlan);
      this.onOpenValue(this, { name: t.amPlanName(s.id), text: d.plan, plan: true });
    } catch (e) { this.setStatus(e.message, 'error'); }
  }

  // openDetail shows the whole batch of a session below the table.
  async openDetail(s) {
    this.shown = s;
    this.detail.hidden = this.split.hidden = !s;
    if (!s) return;
    const text = h('pre', { class: 'am-sql', tabindex: '0', text: s.statement });
    const running = h('span', { class: 'muted' });
    this.ended = h('span', { class: 'am-bad', hidden: true, text: t.amEnded });
    this.btnKill = h('button', { class: 'danger', text: t.amKill, title: this.canKill ? null : t.amCannotKill, onclick: () => this.kill(s) });
    this.btnKill.disabled = !this.canKill || !s.user;
    this.detail.replaceChildren(h('div', { class: 'am-detail-head' }, h('strong', { text: t.amSession(s.id) }), h('span', { text: [s.login, s.host, s.app].filter(Boolean).join(' · ') }), running, this.ended,
      h('span', { class: 'spacer' }),
      h('button', { text: t.amShowPlan, disabled: !s.active, onclick: () => this.sessionPlan(s) }),
      h('button', { text: t.amEditQuery, onclick: () => this.onScript(this.profile, text.textContent) }), this.btnKill,
      h('button', { text: '×', 'aria-label': t.closeTab, title: t.closeTab, onclick: () => { this.tables[this.page].select(null); this.focus(); } })), text);
    try {
      const d = await this.sessionText(s);
      if (this.shown !== s) return;
      if (d.text) text.textContent = d.text;
      // In a procedure, the text is its source: show the call too.
      if (d.input && d.input.trim() !== d.text.trim()) text.before(h('div', { class: 'am-input', title: d.input }, h('span', { class: 'muted', text: t.amInput }), h('code', { text: d.input.replace(/\s+/g, ' ').slice(0, 500) })));
      running.textContent = d.statement ? '' : t.amLastBatch;
      // Mark the running statement in its batch.
      const at = d.statement && d.statement !== d.text ? d.text.indexOf(d.statement) : -1;
      if (at >= 0) {
        const mark = h('mark', { text: d.statement });
        text.replaceChildren(d.text.slice(0, at), mark, d.text.slice(at + d.statement.length));
        text.scrollTop = Math.max(0, mark.offsetTop - text.offsetTop - 20);
      }
    } catch { /* it ended: the next snapshot says so */ }
  }

  markEnded(gone) {
    this.ended.hidden = !gone;
    if (gone) this.btnKill.disabled = true;
  }

  async kill(s) {
    const env = envOf(this.profile);
    const ref = { id: s.id, start: s.start };
    const now = this.now.sessions.find((x) => x.id === s.id && x.start === s.start) || s;
    try {
      const { script } = await this.call('activity.kill-script', ref);
      const did = await scriptDialog({
        title: t.amKillTitle(s.id), text: t.amKillText(now, this.victims?.get(s.id) || 0), script, okText: t.amKill, danger: true, env,
        type: env === 'prod' ? String(s.id) : '', typeText: t.amTypeSession(s.id),
        run: () => this.call('activity.kill', { ...ref, about: [s.login, s.host, s.app].filter(Boolean).join(', ') }),
        onScript: (text) => this.onScript(this.profile, text),
      });
      if (did === 'run') { await this.poll(); this.setStatus(t.amKilled(s.id)); }
    } catch (e) { this.setStatus(e.message, 'error'); }
  }
}
