import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { Editor } from './editor.js';
import { Completion } from './complete.js';
import { Hints } from './hints.js';
import { Find } from './find.js';
import { namesOf } from './names.js';
import { ResultGrid } from '../results/result-grid.js';
import { changedOptions, cleanOptions, optionsDialog, ownDefaults } from './options.js';
import { TextResults } from '../results/text-result.js';
import { StatisticsView } from '../results/statistics.js';
import { isPlan, kindOf } from '../document/format.js';
import { writeFile } from './files.js';
import { askDialog } from '../../ui/ask-dialog.js';
import { envOf, setEnv } from '../../core/env.js';
import { FORMATS, exportRows } from '../results/export.js';
import { saveBlob } from '../../core/save.js';
import { openMenu } from '../../ui/menu.js';
import { PlanView, missingIndexScript } from '../plan/plan.js';
import { splitter } from '../../ui/splitter.js';

const MAX_SCRIPT = 64 << 20; // bytes of one message (maxScript in server.go)

// QueryTab is one editor tab: its own connection (SPID), editor, results,
// messages and status. The shell shows the active tab's status.
export class QueryTab {
  constructor({ id, n, profile, text, file, options, sock, onChange, onNeedPassword, onConnectFailed, onOpenScript, onOpenValue }) {
    Object.assign(this, { id, n, profile, sock, onChange, onNeedPassword, onConnectFailed, onOpenScript, onOpenValue });
    this.options = options ? cleanOptions(options) : ownDefaults();
    this.text = null; // the results as text, or null when they go to grids
    this.actualPlan = false; // Include Actual Execution Plan (Ctrl+M)
    this.batch = 0;
    this.session = null;    // {spid, database, server, name}
    this.running = false;
    this.openTran = 0;      // transactions the last run left open
    this.grids = [];
    this.totalRows = 0;
    this.elapsed = 0;
    this.started = 0;
    this.wanted = false;    // connected or connecting; else profile is only the last one used
    this.status = { text: t.notConnected, kind: '' };

    this.el = h('div', { class: 'workspace' });
    this.editorPane = h('section', { class: 'editor-pane' });
    this.resultsPane = h('section', { class: 'results-pane' });
    this.el.append(this.editorPane, splitter({ pane: this.editorPane, other: this.resultsPane, above: true, label: t.splitter }), this.resultsPane);
    this.editor = new Editor(this.editorPane, text ?? t.welcome);
    // file is the .sql file of the tab, if any; saved is its text there
    // (null: not known, so the tab counts as changed).
    this.file = file || null;
    this.saved = file?.changed ? null : this.editor.getValue();
    this.editor.ta.addEventListener('input', () => this.onChange(this, 'text'));
    this.names = null;      // IntelliSense names of the connection
    this.asks = new Map();  // requests for names on their way
    this.nextAsk = 0;
    const source = () => this.names && this.session && { names: this.names, ask: this.askNames, database: this.session.database };
    this.assist = new Completion(this.editor, source);
    this.hints = new Hints(this.editor, source);
    this.find = new Find(this.editor);
    this.initResults();
    sock.on(id, (m) => this.onMessage(m));
  }

  // who is the login the tab runs as. The strip shows it on its own, so that
  // a long title does not cut it off.
  get who() { return this.session?.server.login || ''; }
  get title() { return this.who ? `${this.shortTitle} (${this.who})` : this.shortTitle; }
  get shortTitle() {
    const base = this.file ? this.file.name + (this.changed ? '*' : '') : `SQLQuery${this.n}`;
    if (!this.session) return base + (this.wanted ? '' : ' (not connected)');
    return `${base} - ${this.session.server.serverName}.${this.session.database}`;
  }

  // ---- file ----

  // changed says whether the file does not have what the editor has.
  get changed() { return !!this.file && this.saved !== this.editor.getValue(); }
  get closeWarning() { return [this.leaveWarning, this.changed ? t.confirmCloseChanged(this.file.name) : ''].filter(Boolean).join('\n\n'); }

  // leaveWarning is what ending the session would lose: SQL Server rolls
  // back an open transaction.
  get leaveWarning() { return !this.running && this.session && this.openTran > 0 ? t.confirmOpenTran(this.openTran) : ''; }

  // leftText is what closing the tab would lose: its text, unless a file or
  // the history has the same.
  get leftText() {
    const sql = this.editor.getValue();
    if (!sql.trim() || sql === t.welcome || sql === t.scriptNotKept || sql === this.ran || this.file && !this.changed) return null;
    const s = this.session;
    return { sql, profile: this.profile || '', server: s?.server.serverName || '', login: s?.server.login || '', database: s?.database || this.database || '' };
  }

  async save(as = false) {
    if (this.savingFile) return;
    this.savingFile = true;
    const text = this.editor.getValue();
    try {
      const file = await writeFile(text, this.file, `SQLQuery${this.n}.sql`, as);
      if (!file) return;
      this.file = file;
      this.saved = text;
      this.onChange(this, 'text');
      if (!this.running) this.setStatus(t.fileSaved(file.name), this.status.kind);
    } catch (e) {
      this.appendMessage(t.fileSaveFailed(e.message), 'error');
      this.showTab('messages');
      if (!this.running) this.setStatus(t.fileSaveFailed(e.message), 'error');
    } finally { this.savingFile = false; }
  }

  initResults() {
    this.tabResults = h('button', { role: 'tab', text: t.results, onclick: () => this.showTab('results') });
    this.tabMessages = h('button', { role: 'tab', text: t.messages, onclick: () => this.showTab('messages') });
    this.tabPlan = h('button', { role: 'tab', text: t.executionPlan, hidden: true, onclick: () => this.showTab('plan') });
    this.tabStats = h('button', { role: 'tab', text: t.statistics, title: t.statisticsTitle, hidden: true, onclick: () => this.showTab('stats') });
    this.statsBody = h('div', { class: 'tab-body' });
    const statsList = h('div', { class: 'stat-list', tabindex: '0' });
    this.statsBody.append(statsList);
    this.stats = new StatisticsView(statsList, { lineText: (n) => this.sent?.sql.split('\n')[n - this.sent.line], onLine: (n) => this.editor.revealLine(n) });
    this.planBody = h('div', { class: 'tab-body plan-body' });
    this.plans = new PlanView(this.planBody, {
      onMissingIndex: (m) => this.onOpenScript(this, missingIndexScript(m, this.source())),
      onShowXml: (xml, n) => this.onOpenValue(this, { name: t.planXmlName(n), text: xml, kind: 'xml' }),
    });
    this.resultsBody = h('div', { class: 'tab-body' });
    this.resultsList = h('div', { class: 'results-list' });
    this.resultsBody.append(this.resultsList);
    this.messagesBody = h('div', { class: 'tab-body' });
    this.messages = h('pre', { class: 'messages', 'aria-live': 'polite' });
    this.messagesBody.append(this.messages);
    this.btnText = h('button', { class: 'toggle', text: t.toText, title: t.toTextTitle, onclick: () => this.toggleText() });
    this.btnOptions = h('button', { text: t.optionsEllipsis, title: t.queryOptions, onclick: () => this.editOptions() });
    this.showOptions();
    this.resultsPane.append(h('div', { class: 'results-head' }, h('div', { class: 'tabs', role: 'tablist' }, this.tabResults, this.tabMessages, this.tabStats, this.tabPlan), this.btnText, this.btnOptions), this.resultsBody, this.messagesBody, this.statsBody, this.planBody);
    this.showTab('results');
  }

  showTab(which) {
    for (const [name, btn, body] of [['results', this.tabResults, this.resultsBody], ['messages', this.tabMessages, this.messagesBody], ['stats', this.tabStats, this.statsBody], ['plan', this.tabPlan, this.planBody]]) {
      btn.setAttribute('aria-selected', String(name === which));
      body.classList.toggle('active', name === which);
    }
    this.shown = which;
    if (which === 'plan') this.plans.flush();
    if (which === 'stats') this.stats.render();
  }

  // ---- query options (ADR-0010) ----

  showOptions() { this.btnText.setAttribute('aria-pressed', String(this.options.text)); }

  // otherOptions are the settings unlike those of a new SSMS window.
  get otherOptions() { return this.session ? changedOptions(this.options, this.caps?.options) : []; }

  // toggleText is for the next execution, like in SSMS.
  toggleText() {
    this.options = { ...this.options, text: !this.options.text };
    this.showOptions();
    this.onChange(this, 'profile');
  }

  async editOptions() {
    if (this.asking || document.querySelector('dialog[open]')) return;
    this.asking = true;
    const o = await optionsDialog({ options: this.options, list: this.caps?.options, presets: this.caps?.optionPresets });
    this.asking = false;
    this.editor.focus();
    if (!o) return;
    if (!this.caps) o.set = this.options.set; // not connected yet: they were not shown
    const old = this.options;
    if (this.session && JSON.stringify(o.set) !== JSON.stringify(old.set)) {
      if (this.running || this.switching) { this.setStatus(t.qoBusy, 'error'); return; }
      this.switching = true;
      this.oldOptions = old;
      this.sock.send({ type: 'options', tab: this.id, options: o.set });
    }
    this.options = o;
    this.showOptions();
    this.onChange(this, 'profile');
  }

  // optionsFailed: the session does not have the options that were asked for.
  optionsFailed(error, options) {
    this.options = options;
    this.showOptions();
    this.appendMessage(error, 'error');
    this.showTab('messages');
    this.setStatus(t.qoFailed, 'error');
  }

  // source names the query in Missing Index Details, as SSMS does.
  source() {
    const s = this.session;
    return s ? `SQLQuery${this.n}.sql - ${s.server.serverName}.${s.database} (${s.server.login} (${s.spid}))` : `SQLQuery${this.n}.sql`;
  }

  get canPlan() { return !!this.session && this.caps?.features?.plans === true; }

  toggleActualPlan() {
    if (!this.canPlan) return;
    this.actualPlan = !this.actualPlan;
    this.onChange(this, 'status');
  }

  // ---- IntelliSense (ADR-0008) ----

  // askNames asks the server for names on this tab's connection. A promise
  // that fails because the tab is gone has error.gone.
  askNames = (call, db = '', data = undefined) => new Promise((resolve, reject) => {
    const req = ++this.nextAsk;
    this.asks.set(req, { resolve, reject });
    this.sock.send({ type: 'names', tab: this.id, req, call, db, data });
  });

  dropAsks() {
    const list = [...this.asks.values()];
    this.asks.clear();
    for (const a of list) a.reject(Object.assign(new Error('gone'), { gone: true }));
  }

  startNames() {
    this.stopNames();
    if (this.caps?.features?.completion !== true) return;
    this.names = namesOf(this.profile);
    this.unwatch = this.names.watch(() => this.onChange(this, 'status'));
    this.names.start(this.askNames, this.session.database);
  }

  stopNames() {
    this.assist.close();
    this.hints.close();
    this.unwatch?.();
    this.names = this.unwatch = null;
    this.dropAsks();
  }

  // checkNames looks for changed objects; refreshNames reads all again.
  checkNames(force = false) { if (this.session) this.names?.check(this.askNames, this.session.database, force); }
  refreshNames() { if (this.session) this.names?.refresh(this.askNames, this.session.database); }
  get namesState() { return this.session && this.names ? this.names.state(this.session.database) : null; }

  toggleResults() { this.resultsPane.classList.toggle('hidden'); }

  // ---- results: context menu and export ----

  gridMenu(e, rs) {
    e.preventDefault();
    const grid = this.grids[rs];
    if (!grid) return;
    let { clientX: x, clientY: y } = e;
    if (e.button !== 2) { // opened with a key
      const r = grid.el.getBoundingClientRect();
      x = r.left + 60; y = r.top + 30;
    }
    this.menu?.close();
    const outside = (ev) => { if (!this.menu?.el.contains(ev.target)) close(); };
    const close = () => { this.menu?.close(); this.menu = null; done(); };
    const done = () => { document.removeEventListener('pointerdown', outside, true); removeEventListener('blur', close); };
    const pick = (fn) => () => { done(); this.menu = null; grid.el.focus({ preventScroll: true }); fn(); };
    // While the query runs the grid has only a part of the rows.
    const save = this.running ? null : Object.entries(FORMATS).map(([id, f]) => [f.label, pick(() => this.saveResults(rs, id))]);
    const s = grid.sel;
    const open = s && !this.running && grid.rows[s.r]?.[s.c] != null ? pick(() => this.openValue(rs, s.r, s.c)) : null;
    this.menu = openMenu([[t.copy, grid.sel ? pick(() => grid.copy()) : null], [t.copyHeaders, grid.sel ? pick(() => grid.copy(true)) : null], null, [t.openValue, open], null, [t.saveResultsAs, save]], x, y,
      () => { done(); this.menu = null; grid.el.focus({ preventScroll: true }); });
    document.addEventListener('pointerdown', outside, true);
    addEventListener('blur', close);
  }

  // openValue shows a value in a tab of its own: a plan as a drawing, XML
  // and JSON laid out. guess: only when the value is one of these.
  openValue(rs, r, c, guess = false) {
    const grid = this.grids[rs];
    const text = grid?.rows[r]?.[c];
    if (text === null || text === undefined) return;
    if (this.running && grid.pieces) { this.setStatus(t.openValueWait, this.status.kind); return; }
    const plan = isPlan(text);
    const kind = plan ? 'xml' : grid.links[c] || kindOf(text);
    if (guess && kind === 'text') return;
    const column = grid.pieces ? kind.toUpperCase() : grid.columns[c].name || t.openValueColumn(c + 1);
    this.onOpenValue(this, { name: grid.pieces ? column : `${column} [${r + 1}]`, text, kind, plan, whole: grid.pieces });
  }

  // saveResults downloads the rows of one grid; the query does not run again.
  async saveResults(rs, format) {
    const { columns, rows, widths } = this.grids[rs];
    const name = `${this.file ? this.file.name.replace(/\.[^.]*$/, '') : `SQLQuery${this.n}`}_Results${this.grids.length > 1 ? '_' + (rs + 1) : ''}.${FORMATS[format].ext}`;
    const before = this.status;
    const say = (text, kind) => { if (!this.running) this.setStatus(text, kind); };
    say(t.saving(name));
    try {
      const { blob, cut, cell } = await exportRows(format, columns, rows, widths);
      saveBlob(name, blob);
      const notes = [cut && t.saveCut(cut), cell && t.saveCell(cell)].filter(Boolean);
      for (const n of notes) this.appendMessage(`${name}: ${n}`);
      if (notes.length) this.showTab('messages');
      say(t.saved(rows.length, name), before.kind);
    } catch (err) {
      this.appendMessage(t.saveFailed(err.message), 'error');
      this.showTab('messages');
      say(t.saveFailed(err.message), 'error');
    }
  }

  appendMessage(text, cls) {
    const line = h('div', { class: cls || null, text });
    this.messages.append(line);
    if (this.text) return [line, this.text.message(text, cls)];
    return [line];
  }

  setStatus(text, kind = '') { this.status = { text, kind }; this.onChange(this, 'status'); }

  // open connects the tab to a profile (password only when not saved).
  open(profile, password = null, database = null) {
    if (this.session || this.profile !== profile) this.sock.send({ type: 'close', tab: this.id });
    if (this.running && this.session) this.stale = true; // until the server says closed
    this.running = false;
    if (database || this.profile !== profile) this.database = database;
    this.profile = profile;
    this.wanted = true;
    this.switching = false;
    this.waiting = undefined;
    this.openTran = 0;
    this.stopNames();
    this.session = null;
    this.setStatus(t.connecting);
    const msg = { type: 'open', tab: this.id, profile };
    if (password !== null) msg.password = password;
    if (database) msg.database = database;
    if (Object.keys(this.options.set).length) msg.options = this.options.set;
    this.sock.send(msg);
    this.onChange(this, 'profile');
  }

  // keepDatabase remembers where the session is, for the next session of the
  // tab: after a lost connection scripts must not run in another database.
  keepDatabase(name) { this.session.database = this.database = name; }

  close() {
    this.sock.send({ type: 'close', tab: this.id });
    this.sock.off(this.id); // it would keep the tab with all its rows
    this.stopNames();
    this.assist.dispose();
    this.hints.dispose();
    this.find.dispose();
    this.editor.dispose();
    this.plans.dispose();
  }

  get canSwitch() { return !!this.session && !this.running && !this.switching && this.caps?.features?.databases === true; }

  // databases are the names for the list in the toolbar.
  get databases() { return this.names?.list ? JSON.parse(this.names.list) : []; }

  useDatabase(name) {
    if (!this.canSwitch || name === this.session.database) return;
    this.switching = true;
    this.sock.send({ type: 'use', tab: this.id, database: name });
    this.onChange(this, 'status');
  }

  get canParse() { return !!this.session && this.caps?.features?.parse === true; }

  // execute runs the script or the selection. With only 'estimated' it
  // asks for the estimated plan (Ctrl+L) and with 'parse' for a check of the
  // syntax (Ctrl+F5); nothing runs then.
  execute(only = '') {
    if (this.running || !this.session) return;
    if (this.switching) { this.waiting = only; return; } // the database first
    if (only === 'estimated' && !this.canPlan) return;
    if (only === 'parse' && !this.canParse) return;
    let { text, line } = this.editor.getSelection();
    if (!text.trim()) return;
    if (!only && this.find.madeSelection) {
      this.askFound(text, line);
      return;
    }
    this.start(text, line, only);
  }

  // askFound: Find selects its match, and Execute runs the selection. A
  // found DELETE without the WHERE of the next line must not run by habit.
  async askFound(text, line) {
    if (this.asking) return;
    this.asking = true;
    const all = this.editor.getValue();
    const what = await askDialog({ title: t.foundTitle, env: envOf(this.profile), text: t.foundText, code: text.length > 2000 ? text.slice(0, 2000) + '…' : text,
      buttons: [['all', t.foundAll, 'primary'], ['found', t.foundOnly]] });
    this.asking = false;
    this.editor.focus();
    if (what === 'all') this.start(all, 1, '');
    else if (what === 'found') this.start(text, line, '');
  }

  // askRisks shows the dangerous statements the server found in a script
  // for a production connection.
  async askRisks(risks, msg) {
    const { database, server } = this.session;
    const loss = risks.find((r) => r.loss);
    const shown = risks.slice(0, 50);
    const ok = await askDialog({ title: t.riskTitle, env: envOf(this.profile), text: t.riskText(risks.length, server.serverName, database),
      body: h('ul', { class: 'risk-list' }, shown.map((r) => h('li', { class: r.loss ? 'loss' : null },
        h('code', { text: r.text }), h('div', { class: 'muted', text: `${t.riskLine(r.line + msg.line - 1)}${r.database ? ', ' + t.riskIn(r.database) : ''}. ${r.reason}` }))),
      risks.length > shown.length ? h('li', { text: t.hintMore(risks.length - shown.length) }) : null),
      type: loss ? loss.database || database : '', buttons: [['run', t.riskRun, 'danger']] });
    this.editor.focus();
    if (ok !== 'run') { this.appendMessage(t.riskStopped); this.showTab('messages'); this.setStatus(t.riskStopped, 'cancel'); return; }
    // The connection or the database may have changed while the dialog was open.
    if (this.running || this.switching || this.session?.database !== database || this.session.server !== server) { this.setStatus(t.riskChanged, 'error'); return; }
    this.start(msg.sql, msg.line, '', msg);
  }

  // start sends a script; confirmed is the message the user agreed to.
  start(text, line, only, confirmed = null) {
    const estimated = only === 'estimated', parse = only === 'parse';
    if (this.running || !this.session) return;
    if (text.length > MAX_SCRIPT / 6 && new Blob([JSON.stringify(text)]).size > MAX_SCRIPT - 10000) {
      this.setStatus(t.scriptTooBig, 'error');
      return;
    }
    this.grids = [];
    this.totalRows = 0;
    this.resultsList.replaceChildren();
    this.messages.replaceChildren();
    this.text = this.options.text && !only ? new TextResults(this.resultsList, this.options.maxChars) : null;
    this.plans.clear();
    this.stats.clear();
    this.tabPlan.hidden = this.tabStats.hidden = true;
    this.estimated = estimated;
    this.parsing = parse;
    this.showTab('results');
    this.running = true;
    this.started = performance.now();
    this.setStatus(parse ? t.parsing : t.executing);
    const msg = confirmed ? { ...confirmed, confirmed: true } : { type: 'execute', tab: this.id, sql: text, line };
    this.sent = msg;
    if (this.options.timeout && !only) msg.timeout = this.options.timeout;
    if (confirmed) { /* with the plan it was sent with */ } else if (parse || estimated) msg.plan = only;
    else if (this.actualPlan && this.canPlan) msg.plan = 'actual';
    this.sock.send(msg);
  }

  cancel() { if (this.running) this.sock.send({ type: 'cancel', tab: this.id }); }

  elapsedMs() { return this.running ? performance.now() - this.started : this.elapsed; }

  // lost is called when the socket dropped: the server-side session is gone.
  lost() {
    if (this.session) this.appendMessage(t.sessionLost, 'error');
    this.stopNames();
    this.session = null;
    this.running = this.switching = this.stale = false;
    this.waiting = undefined;
    this.openTran = 0;
    if (this.wanted) this.setStatus(t.disconnected, 'error');
  }

  runWaiting() {
    if (this.waiting === undefined) return;
    const only = this.waiting;
    this.waiting = undefined;
    this.execute(only);
  }

  onMessage(m) {
    // What the session before this one still sends does not belong here.
    if (this.stale) { if (m.type === 'closed') this.stale = false; return; }
    switch (m.type) {
      case 'lost': { // the connection broke; the tab goes on with a new one
        const { spid, database } = this.session || {};
        this.appendMessage(t.connectionLost(spid), 'error');
        this.showTab('messages');
        this.session = null;
        this.open(this.profile, null, database);
        break;
      }
      case 'opened':
        this.session = { spid: m.spid, database: m.database, server: m.server, name: m.name };
        this.keepDatabase(m.database);
        setEnv(this.profile, m.env);
        this.caps = m.caps; // what this connection can do (ADR-0006)
        this.editor.setLanguage(m.caps?.languages?.[0]?.id);
        this.startNames();
        this.setStatus(t.connected);
        this.onChange(this, 'profile'); // persist the database
        if (m.databaseError) { // never run a script in the wrong database
          this.autoRun = false;
          this.appendMessage(m.databaseError, 'error');
          this.showTab('messages');
        }
        if (m.optionsError) { this.autoRun = false; this.optionsFailed(m.optionsError, { ...this.options, set: {} }); }
        if (this.autoRun) { this.autoRun = false; this.execute(); }
        break;
      case 'confirm':
        this.running = false;
        this.elapsed = 0;
        this.setStatus(t.riskWaiting);
        this.askRisks(m.risks || [], this.sent);
        break;
      case 'options':
        this.switching = false;
        if (m.error) {
          this.waiting = undefined; // never run with other options than asked for
          this.optionsFailed(m.error, { ...this.options, set: this.oldOptions.set });
        }
        this.onChange(this, 'profile');
        this.runWaiting();
        break;
      case 'database':
        this.switching = false;
        if (this.session && m.database) this.keepDatabase(m.database);
        if (m.error) {
          this.waiting = undefined; // never run a script in the wrong database
          this.appendMessage(m.error, 'error');
          this.showTab('messages');
          this.setStatus(m.error, 'error');
        } else this.checkNames(true);
        this.onChange(this, 'profile');
        this.runWaiting();
        break;
      case 'resultset':
        this.stats.next();
        if (this.text) { this.text.resultSet(m.columns); break; }
        this.grids[m.rs] = new ResultGrid(this.resultsList, m.columns, (kind) => this.setStatus(kind === 'big' ? t.copyTooBig : t.noClipboard, 'error'), (r, c, guess) => this.openValue(m.rs, r, c, guess));
        this.grids[m.rs].el.addEventListener('contextmenu', (e) => this.gridMenu(e, m.rs));
        break;
      case 'rows':
        if (this.text) this.text.rows(m.rows); else this.grids[m.rs]?.addRows(m.rows);
        if (this.grids[m.rs]?.pieces) this.totalRows += this.grids[m.rs].counted ? 0 : 1; // one value in pieces
        else this.totalRows += m.rows.length;
        if (this.grids[m.rs]) this.grids[m.rs].counted = true;
        this.sock.send({ type: 'ack', tab: this.id });
        this.onChange(this, 'rows');
        break;
      case 'message':
        if (m.error) {
          const els = this.appendMessage(t.msgHeader(m) + '\n' + m.text, 'error');
          if (m.line && !m.proc) for (const el of els) el.addEventListener('click', () => this.editor.revealLine(m.line));
        } else {
          this.appendMessage(m.text);
          if (m.stats) { this.stats.add(m, this.batch); this.tabStats.hidden = false; }
        }
        break;
      case 'batch':
        this.batch = m.batch;
        break;
      case 'plan':
        this.plans.add(m.plan, this.batch);
        this.tabPlan.hidden = false;
        break;
      case 'affected':
        this.stats.next();
        this.appendMessage(t.rowsAffected(m.count));
        break;
      case 'done': {
        this.elapsed = m.elapsedMs;
        this.openTran = m.openTran || 0;
        if (this.sent && (!this.sent.plan || this.sent.plan === 'actual')) this.ran = this.sent.sql;
        this.running = false;
        if (m.database && this.session) this.keepDatabase(m.database);
        this.checkNames(true); // the script may have changed objects
        if (m.cancelled) { this.appendMessage(t.canceled, 'error'); this.setStatus(t.canceled, 'cancel'); }
        else if (m.failure) { this.appendMessage(m.failure, 'error'); this.setStatus(t.failed, 'error'); }
        else if (m.errors > 0) this.setStatus(t.withErrors, 'error');
        else this.setStatus(this.parsing ? t.parsed : t.success);
        if (this.parsing && !m.errors && !m.failure && !m.cancelled) this.appendMessage(t.parsed);
        if (this.shown === 'stats') this.stats.render();
        this.appendMessage('\n' + t.completionTime(localTimestamp(new Date())));
        if (this.text) { if (this.plans.count && !this.totalRows) this.showTab('plan'); } // the messages are in the text
        else if (m.errors > 0 || m.failure) this.showTab('messages');
        else if (this.estimated && this.plans.count) this.showTab('plan');
        else if (this.grids.length === 0) this.showTab(this.plans.count ? 'plan' : 'messages');
        break;
      }
      case 'names': {
        const a = this.asks.get(m.req);
        this.asks.delete(m.req);
        if (m.error) a?.reject(new Error(m.error)); else a?.resolve(m.data);
        break;
      }
      case 'closed':
        break;
      case 'fail':
        this.switching = false;
        this.waiting = undefined;
        if (m.code === 'password') { this.setStatus(t.passwordNeeded, 'error'); this.onNeedPassword(this); break; }
        this.appendMessage(m.text, 'error');
        this.showTab('messages');
        if (!this.session && !this.running) { this.setStatus(t.notConnected, 'error'); this.onConnectFailed(this, m.text); break; }
        this.running = false;
        this.setStatus(this.session ? t.failed : t.notConnected, 'error');
        break;
    }
  }
}

// SSMS style: 2026-12-24T21:50:54.1790000+01:00
export function localTimestamp(d) {
  const p = (n, w = 2) => String(n).padStart(w, '0');
  const off = -d.getTimezoneOffset();
  const sign = off >= 0 ? '+' : '-';
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}` +
    `.${p(d.getMilliseconds(), 3)}0000${sign}${p(Math.floor(Math.abs(off) / 60))}:${p(Math.abs(off) % 60)}`;
}
