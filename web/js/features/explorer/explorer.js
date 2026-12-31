import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { openMenu } from '../../ui/menu.js';
import { saveText } from '../../core/save.js';
import { copyText } from '../../core/clipboard.js';
import { generateDialog } from './generate.js';
import { backupDialog } from '../maintenance/backup.js';
import { checkDBDialog } from '../maintenance/checkdb.js';
import { indexDialog } from '../maintenance/indexes.js';
import { dropDatabaseDialog } from '../maintenance/drop-database.js';
import { restoreDialog } from '../maintenance/restore.js';
import { operatorDialog } from '../maintenance/operator.js';
import { historyDialog, jobDialog } from '../agent/job.js';
import { stopNote } from '../agent/run-text.js';
import { mailDialog } from '../maintenance/mail.js';
import { dropDialog, loginDialog, userDialog } from '../security/security.js';
import { failoverDialog } from '../availability/failover.js';
import { createDialog } from '../availability/create.js';
import { listenerDialog } from '../availability/listener.js';
import { propsDialog } from '../availability/props.js';
import { cleanupDialog } from '../maintenance/cleanup.js';
import { wheelRows } from './wheel.js';
import { envBadge, envOf, setEnv, onEnv } from '../../core/env.js';
import { Search } from './search.js';
import { sure } from '../../ui/sure.js';

// Object Explorer: the SSMS tree, loaded node by node over the query
// socket. What appears is what the SQL Server login may see (ADR-0009).
// The engine gives every node its actions (ADR-0006), so the menu never
// asks which engine or which kind of object it is.

const ICONS = {
  diagram: '⧈', plan: '☰',
  server: '▣', database: '⛁', table: '▦', view: '◫', procedure: '⚙', function: 'ƒ',
  column: '▫', 'column-pk': '◆', 'column-fk': '◇', 'key-pk': '◆', 'key-uq': '◈', 'key-fk': '◇',
  'constraint-check': '✓', 'constraint-default': '≔', trigger: '⚡', synonym: '↷', index: '≣', statistic: '▤',
  parameter: '@', returns: '↩',
  login: '☻', user: '☻', serverrole: '⊕', dbrole: '⊕', approle: '⊕', credential: '¤', schema: '▢',
  audit: '◉', auditspec: '◉', backupdevice: '⊟', linkedserver: '⇆', servertrigger: '⚡',
  ag: '⊞', agreplica: '▣', agdatabase: '⛁', aglistener: '◎', xesession: '◌', dbmail: '✉',
  agent: '⚙', 'agent-running': '▶', 'agent-stopped': '■',
  job: '▸', 'job-idle': '▸', 'job-failed': '✕', 'job-canceled': '⊘', alert: '⚠', operator: '☎',
};

const ddlScripts = new Set(['create', 'alter', 'drop', 'drop-create']);

export class ObjectExplorer {
  // opts: sock, storeKey, reconnect (bring back the last servers), connectDialog, onNewQuery(profile, db), onRunScript(profile, db, script), onScript(profile, text),
  // onDiagram(profile, db, {id, name} | null), onEditTop(profile, db, {id, schema, name}), onActivity(profile), onAvailability(profile, group), onJob(job), onConnected()
  constructor(el, opts) {
    Object.assign(this, opts);
    this.el = el;
    this.servers = new Map(); // profile id -> server root item
    this.req = 0;
    this.pending = new Map(); // req -> {resolve, reject}
    this.selected = null;

    const btnConnect = h('button', { title: t.oeConnect, text: '⇄', 'aria-label': t.oeConnect, onclick: () => this.connectNew() });
    const btnRefresh = h('button', { title: t.oeRefreshTitle, text: '⟳', 'aria-label': t.refresh, onclick: () => this.selected && this.refresh(this.selected) });
    this.tree = h('ul', { class: 'tree', role: 'tree', 'aria-label': t.objectExplorer, tabindex: '0' });
    this.empty = h('div', { class: 'oe-empty' }, h('p', { text: t.oeEmpty }), h('button', { text: t.connectEllipsis, onclick: () => this.connectNew() }));
    el.append(h('div', { class: 'oe-head' }, h('span', { class: 'oe-title', text: t.objectExplorer }), btnConnect, btnRefresh), this.tree, this.empty);
    this.search = new Search(this);

    this.tree.addEventListener('keydown', (e) => this.onKey(e));
    // Anywhere in this pane, its buttons too, F5 is Refresh and must never
    // reach the shell, where it executes the query.
    el.addEventListener('keydown', (e) => {
      if (e.key !== 'F5') return;
      e.preventDefault();
      e.stopPropagation();
      if (this.search.active) this.search.run(true);
      else if (this.selected) this.refresh(this.selected);
    });
    this.tree.addEventListener('focus', () => { if (!this.selected && this.servers.size) this.select(this.servers.values().next().value); });
    this.withMenu(this.tree);

    onEnv(() => this.servers.forEach((s) => this.markEnv(s)));
    let saved = [];
    if (this.reconnect) try { saved = JSON.parse(sessionStorage.getItem(this.storeKey) ?? localStorage.getItem(this.storeKey)) || []; } catch { /* ignore */ }
    for (const id of saved) this.add(id);
    this.updateEmpty();
    this.watch();
  }

  // withMenu opens the context menu of the items in a list. The wheel closes
  // it: it must not stay over rows that have moved.
  withMenu(list) {
    wheelRows(list, () => this.closeMenu());
    list.addEventListener('contextmenu', (e) => {
      const li = e.target.closest('li[role=treeitem]');
      if (!li) return;
      e.preventDefault();
      this.select(li._item, false);
      this.menu(li._item, e.clientX, e.clientY);
    });
  }

  // Every window has its own servers, and only a reload brings them back.
  persist() { sessionStorage.setItem(this.storeKey, JSON.stringify([...this.servers.keys()])); }
  updateEmpty() { this.empty.hidden = this.servers.size > 0; this.search.update(); }
  has(profile) { return this.servers.has(profile); }

  // current is the server of the selected item, or the only one. Among more
  // servers the user has to choose.
  current() { return this.selected?.server || (this.servers.size === 1 ? this.servers.values().next().value : null); }

  // place is where a new query goes when no tab says so: the current server,
  // in the database of the selected item.
  place() {
    const server = this.current();
    if (!server?.connected) return null;
    const d = this.selected?.data;
    const offline = d?.kind === 'database' && !d.actions?.includes('query.new');
    return { profile: server.profile, db: (!offline && d?.db) || null };
  }

  // focus goes to the tree, on this server if it is there. Otherwise it must
  // not go to a tree of more servers with none selected: that selects the
  // first one, and the next query would run there. It tells whether it went.
  focus(profile) {
    const server = this.servers.get(profile);
    if (server && this.selected?.server !== server) this.select(server);
    if (!this.current() && this.servers.size) return false;
    this.tree.focus();
    return true;
  }

  // ---- servers ----
  add(profile, password = null) {
    if (this.servers.has(profile)) {
      const it = this.servers.get(profile);
      if (!it.connected) this.connect(it, password);
      return;
    }
    const item = this.item({ kind: 'server', label: t.connecting }, null);
    item.profile = profile;
    item.tab = 'oe:' + profile;
    this.servers.set(profile, item);
    this.tree.append(item.li);
    this.sock.on(item.tab, (m) => this.onServerMessage(item, m));
    this.connect(item, password);
    this.persist();
    this.updateEmpty();
  }

  connect(item, password = null) {
    item.connected = false;
    this.setState(item, 'loading');
    const msg = { type: 'oe-connect', tab: item.tab, profile: item.profile };
    if (password !== null) msg.password = password;
    this.sock.send(msg);
  }

  // After the socket reconnects the server forgot the explorer connections.
  reconnectAll() {
    for (const it of this.servers.values()) { this.collapse(it, true); this.connect(it); }
    // What was selected inside a server is no longer in the tree.
    if (this.selected && !this.selected.li.isConnected) { this.selected = null; this.search.update(); }
    for (const p of this.pending.values()) p.reject(new Error(t.disconnected));
    this.pending.clear();
  }

  disconnect(item) {
    this.sock.send({ type: 'oe-close', tab: item.tab });
    this.servers.delete(item.profile);
    item.li.remove();
    // Nothing may still point at this server: what is selected can be a
    // database or folder in it, and the search box follows the selection.
    const inside = this.selected?.server === item;
    if (inside) this.selected = null;
    if (this.search.server === item) { this.search.input.value = ''; this.search.close(); }
    this.persist();
    this.updateEmpty();
    const next = this.servers.values().next().value;
    if (inside && next) this.select(next); else this.search.update();
  }

  async connectNew() {
    const r = await this.connectDialog();
    if (r) this.add(r.profile.id, r.password);
  }

  onServerMessage(item, m) {
    switch (m.type) {
      case 'oe-connected': {
        item.connected = true;
        setEnv(item.profile, m.env);
        this.markEnv(item);
        item.caps = m.caps;
        item.data.actions = m.caps?.rootActions || [];
        item.connName = m.name;
        this.nameServer(item, m.server);
        this.setState(item, '');
        this.markDown(item, '');
        this.search.update();
        this.onConnected?.();
        if (!item.expanded) this.expand(item);
        break;
      }
      case 'oe-moved':
        this.nameServer(item, m.server);
        this.refresh(item); // the databases, logins and jobs of another server
        this.search.update();
        break;
      case 'oe-progress': this.pending.get(m.req)?.onProgress?.(m.done, m.total); break;
      case 'oe-nodes':
      case 'oe-script':
      case 'oe-result': {
        const p = this.pending.get(m.req);
        if (!p) return;
        this.pending.delete(m.req);
        if (m.error) p.reject(Object.assign(new Error(m.error), { code: m.code, data: m.data }));
        else p.resolve(m.type === 'oe-script' ? m.text : m.type === 'oe-result' ? m.data : (m.nodes || []));
        break;
      }
      case 'fail':
        if (m.code === 'password') {
          this.setState(item, 'error', t.passwordNeeded);
          this.connectDialog({ askPasswordFor: item.profile }).then((r) => {
            if (!r || this.servers.get(item.profile) !== item) return;
            // The user may have chosen another connection there.
            if (r.profile.id === item.profile) this.connect(item, r.password); else this.add(r.profile.id, r.password);
          });
          return;
        }
        item.data.label = item.data.label === t.connecting ? t.oeFailed : item.data.label;
        item.labelEl.textContent = item.data.label;
        this.setState(item, 'error', m.text);
        break;
    }
  }

  nameServer(item, s) {
    item.serverInfo = s;
    item.data.label = `${s.listener ? `${s.listener} → ` : ''}${s.serverName} (${s.product} ${s.version} - ${s.login})`;
    item.labelEl.textContent = item.data.label;
    item.labelEl.title = `${item.connName}\n${item.data.label}${s.listener ? `\n${t.oeListener}` : ''}`;
  }

  // own are the connected servers, without a listener: that is one of them,
  // and another one after a failover.
  own() { return [...this.servers.values()].filter((s) => s.connected && !s.serverInfo?.listener); }

  request(server, type, data, extra = {}) {
    return new Promise((resolve, reject) => {
      const req = ++this.req;
      this.pending.set(req, { resolve, reject });
      this.sock.send({ type, tab: server.tab, req, node: { kind: data.kind, db: data.db, id: data.id, name: data.name, ...data.of }, ...extra });
    });
  }

  children(server, data) { return this.request(server, 'oe-children', data); }

  // call runs an operation on the explorer connection of profile, in db
  // (database diagrams, editing rows).
  call(profile, call, db, data, onProgress) {
    const server = this.servers.get(profile);
    if (!server?.connected) return Promise.reject(new Error(t.noConnection));
    return new Promise((resolve, reject) => {
      const req = ++this.req;
      this.pending.set(req, { resolve, reject, onProgress });
      this.sock.send({ type: 'oe-call', tab: server.tab, req, call, db, data });
    });
  }

  markEnv(item) {
    item.envEl?.remove();
    item.envEl = envBadge(item.profile, true);
    if (item.envEl) item.labelEl.before(item.envEl); // in view even when the name is long
  }

  capsOf(profile) { return this.servers.get(profile)?.caps || null; }
  serverName(profile) { return this.servers.get(profile)?.serverInfo?.serverName || ''; }

  // refreshDiagrams reloads the Database Diagrams folder of db if open.
  refreshDiagrams(profile, db) { this.refreshFolder(profile, 'diagrams', db); }

  refreshFolder(profile, kind, db = '') {
    const walk = (it) => {
      if (it.data.kind === kind && (it.data.db || '') === db) { if (it.kids) this.refresh(it); return; }
      it.kids?.forEach(walk);
    };
    const s = this.servers.get(profile);
    if (s) walk(s);
  }

  async setUpMail(item) {
    try {
      await mailDialog({ ...this.placeOf(item.server, null), server: item.server.serverInfo.serverName });
    } catch (e) { this.showError(item, e.message); }
  }

  // readRoles writes the present roles of the servers next to their
  // availability groups and replicas, where these are open in the tree. Only
  // the labels change; a folder with other nodes than before is refreshed.
  async readRoles() {
    if (this.readingRoles) return;
    this.readingRoles = true;
    const folders = [];
    const walk = (it) => { if (it.kids && ['ags', 'agreplicas'].includes(it.data.kind)) folders.push(it); it.kids?.forEach(walk); };
    for (const s of this.servers.values()) if (s.connected && !s.downEl) walk(s);
    await Promise.all(folders.map(async (f) => {
      let nodes;
      try { nodes = await this.children(f.server, f.data); } catch { return; } // the next time, or Refresh says why
      if (!f.li.isConnected || !f.kids || f.refreshing) return;
      const now = new Map(nodes.map((n) => [n.name || n.label, n]));
      const key = (k) => k.data.name || k.data.label;
      if (now.size !== f.kids.length || !f.kids.every((k) => now.has(key(k)))) { this.refresh(f); return; }
      for (const k of f.kids) {
        const { label } = now.get(key(k));
        if (label === k.data.label) continue;
        k.data.label = k.labelEl.textContent = k.labelEl.title = label;
      }
    }));
    this.readingRoles = false;
  }

  // watch asks the servers every few seconds whether they answer, so that one
  // that went down is seen in the tree at once, whatever is open.
  async watch() {
    clearTimeout(this.watchTimer);
    if (!document.hidden) {
      await Promise.all([...this.servers.values()].filter((s) => s.connected).map(async (s) => {
        try { await this.call(s.profile, 'server.ping', '', {}); this.markDown(s, ''); } catch (e) {
          if (s.connected && this.sock.connected !== false) this.markDown(s, e.message);
        }
      }));
    }
    this.watchTimer = setTimeout(() => this.watch(), 5000);
  }

  markDown(server, why) {
    if (!!server.downEl === !!why) return;
    server.li.classList.toggle('oe-down', !!why);
    server.downEl?.remove();
    server.downEl = null;
    if (why) {
      server.downEl = h('span', { class: 'oe-down-mark', role: 'img', 'aria-label': t.oeDown, title: `${t.oeDown}\n${why}`, text: t.oeDownMark });
      server.labelEl.before(server.downEl);
    } else this.readRoles();
  }

  // rescue is a forced failover, or the way back for the old primary. It is
  // done through a server that answers.
  rescue(from, group, mode, id, only) {
    const all = this.own().filter((s) => s.caps?.features?.maintenance);
    const server = all.find((s) => s.profile === from && !s.downEl) || all.find((s) => !s.downEl && s.caps.features.alwaysOn) || this.servers.get(from);
    if (!server) return;
    failoverDialog({ mode, group, id, only, env: envOf(from), call: (name, data, onProgress) => this.call(server.profile, name, '', data, onProgress),
      onDone: () => { this.readRoles(); this.onFailedOver(group); } });
  }

  // failover opens the dialog; the other servers of the group must be
  // connected here too.
  // It is done from the primary, whichever server it was opened on.
  async failover(from, group, primary = '') {
    const profile = await this.primaryOf(from, group, primary);
    if (!this.servers.get(profile)?.connected) return;
    failoverDialog({ group, env: envOf(profile), call: (name, data, onProgress) => this.call(profile, name, '', data, onProgress), onDone: () => {
      this.readRoles();
      this.onFailedOver(group);
    } });
  }

  // primaryOf is the connection to the primary of a group, or from itself.
  async primaryOf(from, group, primary = '') {
    if (!primary) try { primary = (await this.call(from, 'ag.get', '', { group })).primary; } catch { /* the dialog says what is wrong */ }
    const to = primary && this.own().find((s) => s.caps?.features?.maintenance && this.serverName(s.profile) === primary);
    return to ? to.profile : from;
  }

  // newGroup makes an availability group with this server as the primary.
  newGroup(item) {
    const { server } = item, profile = server.profile;
    createDialog({ ...this.placeOf(server, null), server: server.serverInfo.serverName, call: (name, data, onProgress) => this.call(profile, name, '', data, onProgress), onDone: (group) => {
      this.refreshKinds('ags', 'databases'); // on the other servers, too
      this.onAvailability(profile, group);
    } });
  }

  // refreshKinds reads the open folders of these kinds again, on all servers.
  refreshKinds(...kinds) {
    const walk = (it) => { if (it.kids && kinds.includes(it.data.kind)) this.refresh(it); else it.kids?.forEach(walk); };
    for (const s of this.servers.values()) if (s.connected && !s.downEl) walk(s);
  }

  // deleteGroup and addListener change a group on its primary, whichever
  // server they were opened on.
  async deleteGroup(from, group) {
    const profile = await this.primaryOf(from, group);
    if (!this.servers.get(profile)?.connected) return;
    failoverDialog({ mode: 'delete', group, only: group, env: envOf(profile), call: (name, data, onProgress) => this.call(profile, name, '', data, onProgress), onDone: () => {
      this.refreshKinds('ags', 'databases');
      this.onFailedOver(group);
    } });
  }

  async addListener(from, group) {
    const server = this.servers.get(await this.primaryOf(from, group));
    if (!server?.connected) return;
    listenerDialog({ ...this.placeOf(server, null), group, onDone: () => this.refreshKinds('aglisteners') });
  }

  // groupProps opens the settings of a group; they are changed on the primary.
  async groupProps(from, group, primary = '') {
    const profile = await this.primaryOf(from, group, primary), server = this.servers.get(profile);
    if (!server?.connected) return;
    await propsDialog({ ...this.placeOf(server, null), group, onDone: () => { this.readRoles(); this.onFailedOver(group); } });
  }

  // agentJob does something with a job, or makes one on their folder. A job
  // that was started is followed in its history.
  async agentJob(item, what) {
    const J = t.job, one = item.data.kind !== 'jobs', name = one ? item.data.label : '', id = one ? item.data.name : '';
    const server = item.server.serverInfo.serverName, place = this.placeOf(item.server, null);
    const again = () => this.refresh(one ? item.parent : item);
    const ask = { start: J.confirmStart, stop: J.confirmStop, delete: (n) => J.confirmDelete(n, server) }[what];
    if (ask && !await sure(what, ask(name) + (what === 'stop' ? stopNote(name) : ''), place.env)) return;
    try {
      if (what === 'edit') { await jobDialog({ ...place, server, onSaved: again }, id); return; }
      if (what === 'enable' || what === 'disable') await place.call('agentjob.enable', { id, title: name, on: what === 'enable' });
      else if (what !== 'history') await place.call(`agentjob.${what}`, { id, title: name });
      if (what === 'history' || what === 'start') await historyDialog({ ...place, name, onEnded: again }, id);
      if (what !== 'history') again();
    } catch (e) { this.showError(item, e.message); }
  }

  // editPrincipal opens a dialog for a login, a user or a database, or for a
  // new one on their folder.
  async editPrincipal(item, dialog) {
    const { kind, id = 0, name = '', db = '' } = item.data, one = kind === 'login' || kind === 'user' || kind === 'database';
    try {
      await dialog({ ...this.placeOf(item.server, db), kind, name, server: item.server.serverInfo.serverName, onSaved: () => this.refresh(one ? item.parent : item) }, one ? id : 0);
    } catch (e) { this.showError(item, e.message); }
  }

  // editOperator is for an operator, or for a new one on their folder.
  async editOperator(item) {
    const one = item.data.kind === 'operator';
    try {
      await operatorDialog({ ...this.placeOf(item.server, null), onSaved: () => this.refresh(one ? item.parent : item) }, one ? item.data.id : 0);
    } catch (e) { this.showError(item, e.message); }
  }

  async deleteOperator(item) {
    const { id, name } = item.data, { profile, serverInfo } = item.server;
    try {
      const { operators } = await this.call(profile, 'operator.list', '', {});
      const jobs = operators.find((o) => o.id === id)?.jobs || [];
      if (!await sure('delete', t.op.confirmDelete(name, serverInfo.serverName, jobs), envOf(profile))) return;
      await this.call(profile, 'operator.delete', '', { id, title: name });
      this.refresh(item.parent);
    } catch (e) { this.showError(item, e.message); }
  }

  async deletePlan(item) {
    const { name, label } = item.data;
    if (!await sure('delete', t.mp.confirmDelete(label, item.server.serverInfo.serverName), envOf(item.server.profile))) return;
    try {
      await this.call(item.server.profile, 'plan.delete', '', { id: name, title: label });
      this.refresh(item.parent);
    } catch (e) { this.showError(item, e.message); }
  }

  async deleteDiagram(item) {
    if (!await sure('delete', t.dgConfirmDelete(item.data.name), envOf(item.server.profile))) return;
    try {
      await this.call(item.server.profile, 'diagram.delete', item.data.db, { id: item.data.id });
      this.refresh(item.parent);
    } catch (e) { this.showError(item, e.message); }
  }

  // columnList is "[a], [b], ..." for a Columns folder (drag to editor).
  async columnList(item) {
    if (item.columnText) return item.columnText;
    const nodes = item.kids ? item.kids.map((k) => k.data) : await this.children(item.server, item.data);
    item.columnText = nodes.map((n) => n.copy).filter(Boolean).join(', ');
    return item.columnText;
  }

  // ---- tree items ----
  item(data, parent) {
    const level = parent ? parent.level + 1 : 1;
    // The object an id belongs to, for the folders under it too.
    if (data.id && data.schema) data.of = { schema: data.schema, object: data.name };
    else if (data.id && parent?.data.id === data.id) data.of = parent.data.of;
    const twisty = h('span', { class: 'twisty', 'aria-hidden': 'true' });
    const icon = h('span', { class: 'ic ic-' + (ICONS[data.kind] ? data.kind : 'folder'), 'aria-hidden': 'true', text: ICONS[data.kind] || '' });
    const labelEl = h('span', { class: 'label', text: data.label, title: data.hint ? `${data.label}\n${data.hint}` : data.label });
    const row = h('div', { class: 'row', style: { paddingLeft: (level - 1) * 16 + 4 + 'px' } }, twisty, icon, labelEl);
    const li = h('li', { role: 'treeitem', 'aria-level': String(level), tabindex: '-1', 'aria-selected': 'false' }, row);
    if (data.disabled) li.classList.add('disabled');
    const item = { data, parent, level, li, row, labelEl, twisty, expanded: false, kids: null, server: parent ? parent.server : null };
    if (!parent) item.server = item;
    li._item = item;
    if (!data.leaf) li.setAttribute('aria-expanded', 'false');
    row.addEventListener('click', (e) => {
      this.select(item, false);
      if (e.target === twisty) this.toggle(item);
    });
    row.addEventListener('dblclick', () => {
      if (item.hit) this.search.show(item);
      else if (!data.leaf) this.toggle(item);
      else if (data.actions?.includes('diagram.open')) this.onDiagram(item.server.profile, data.db, { id: data.id, name: data.name });
    });
    // Drag to the editor, as in SSMS: a node gives its name, the Columns
    // folder its column list. The columns are fetched when the button goes
    // down, so they are there when the drag starts.
    if (data.copy || data.kind === 'columns') {
      row.draggable = true;
      if (data.kind === 'columns') row.addEventListener('pointerdown', () => this.columnList(item).catch(() => {}));
      row.addEventListener('dragstart', (e) => {
        const text = data.kind === 'columns' ? item.columnText : data.copy;
        if (!text) { e.preventDefault(); return; }
        e.dataTransfer.setData('text/plain', text);
        e.dataTransfer.effectAllowed = 'copy';
      });
    }
    return item;
  }

  setState(item, state, title) {
    item.row.classList.toggle('loading', state === 'loading');
    item.row.classList.toggle('error', state === 'error');
    item.row.title = title || '';
  }

  // select scrolls to the item only for the keys. After a click nothing may
  // move, or the second click of a double-click lands on another row.
  select(item, scroll = true) {
    if (this.selected) { this.selected.li.setAttribute('aria-selected', 'false'); this.selected.li.tabIndex = -1; }
    this.selected = item;
    if (!item.hit) this.search.update();
    item.li.setAttribute('aria-selected', 'true');
    item.li.tabIndex = 0;
    item.li.focus({ preventScroll: true });
    if (!scroll) return;
    const list = item.li.closest('.tree'), r = item.row.getBoundingClientRect(), top = list.getBoundingClientRect().top;
    if (r.top < top) list.scrollTop -= top - r.top;
    else if (r.bottom > top + list.clientHeight) list.scrollTop += r.bottom - top - list.clientHeight;
  }

  toggle(item) { if (item.expanded) this.collapse(item); else this.expand(item); }

  collapse(item, forget = false) {
    if (item.data.leaf) return;
    item.expanded = false;
    item.li.setAttribute('aria-expanded', 'false');
    if (item.group) item.group.hidden = true;
    if (item.filterEl) item.filterEl.hidden = true;
    if (forget) { item.group?.remove(); item.group = null; item.kids = null; item.columnText = null; }
  }

  // expand opens a node and loads its children the first time. Everyone who
  // waits for a node that is loading gets the same promise.
  expand(item) {
    if (item.data.leaf) return Promise.resolve();
    item.opening ??= this.open(item).finally(() => { item.opening = null; });
    return item.opening;
  }

  async open(item) {
    if (item.server && !item.server.connected) { this.connect(item.server); return; }
    if (!item.kids) {
      this.setState(item, 'loading');
      try {
        const nodes = await this.children(item.server, item.data);
        this.fillKids(item, nodes);
        this.setState(item, '');
      } catch (e) {
        this.setState(item, 'error', e.message);
        this.showError(item, e.message);
        return;
      }
    }
    item.expanded = true;
    item.li.setAttribute('aria-expanded', 'true');
    item.group.hidden = false;
    this.applyFilter(item);
  }

  // ---- filter of one folder (SSMS: Filter Settings) ----

  // canFilter: folders that list objects.
  canFilter(item) { return !!item.parent && !item.hit && !item.data.leaf && !ICONS[item.data.kind]; }

  async openFilter(item) {
    await this.expand(item);
    if (!item.kids) return;
    if (!item.filterEl) {
      const input = h('input', { type: 'search', placeholder: t.oeFilter, 'aria-label': `${t.oeFilter}: ${item.data.label}` });
      input.addEventListener('input', () => { item.filter = input.value; this.applyFilter(item); });
      input.addEventListener('keydown', (e) => {
        if (e.key === 'F5') return;
        if (e.key === 'Escape') { e.preventDefault(); this.clearFilter(item); this.select(item); }
        else if (e.key === 'Enter' || e.key === 'ArrowDown') { e.preventDefault(); const k = item.kids.find((x) => !x.li.hidden); if (k) this.select(k); }
        else if (e.ctrlKey || e.altKey || e.metaKey || /^F\d/.test(e.key)) return;
        e.stopPropagation(); // the tree has its own keys
      });
      item.filterEl = h('div', { class: 'oe-filter', style: { paddingLeft: item.level * 16 + 22 + 'px' } }, input);
      item.row.after(item.filterEl);
    }
    item.filterEl.querySelector('input').focus();
  }

  clearFilter(item) {
    item.filter = '';
    item.filterEl?.remove();
    item.filterEl = null;
    this.applyFilter(item);
  }

  // applyFilter hides the children without all the words. Folders in the
  // folder (System Tables) stay.
  applyFilter(item) {
    const words = (item.filter || '').toLowerCase().split(/\s+/).filter(Boolean);
    let shown = 0, all = 0;
    for (const k of item.kids || []) {
      const label = k.data.label.toLowerCase();
      const folder = !k.data.name && !k.data.leaf;
      k.li.hidden = !folder && !words.every((w) => label.includes(w));
      if (!folder) { all++; if (!k.li.hidden) shown++; }
    }
    if (item.filterEl) item.filterEl.hidden = !item.expanded;
    item.labelEl.textContent = item.data.label + (words.length ? ' ' + t.oeFiltered(shown, all) : '');
  }

  // reveal opens the tree along a path of { kind, name, id } and selects
  // the last node.
  async reveal(server, path) {
    let at = server;
    for (const step of path) {
      await this.expand(at);
      const next = at.kids?.find((k) => k.data.kind.split('-')[0] === step.kind && (!step.name || k.data.name === step.name) && (!step.id || k.data.id === step.id));
      if (!next) { this.select(at); return false; }
      if (next.li.hidden) this.clearFilter(at);
      at = next;
    }
    this.select(at);
    at.row.scrollIntoView({ block: 'center' });
    return true;
  }

  // say shows a message over the bottom of the pane, where it moves no row
  // when it comes or goes. A click takes it away.
  say(cls, role, text, ms) {
    clearTimeout(this.sayTimer);
    this.saidEl?.remove();
    const el = this.saidEl = h('div', { class: 'oe-say ' + cls, role, text, onclick: () => el.remove() });
    this.el.append(el);
    this.sayTimer = setTimeout(() => el.remove(), ms);
  }

  showError(item, text) {
    this.say('oe-error', 'alert', `${item.data.label}: ${text}`, 15000);
  }

  // refresh keeps the old children until the new ones are there, and the
  // place where the tree is scrolled to.
  async refresh(item) {
    if (item.data.leaf) item = item.parent || item;
    if (!item.parent && !item.connected) { this.connect(item); return; }
    if (!item.expanded || !item.kids) { this.collapse(item, true); this.expand(item); return; }
    if (item.refreshing) return;
    item.refreshing = true;
    this.setState(item, 'loading');
    try {
      const nodes = await this.children(item.server, item.data);
      if (!item.li.isConnected || !item.expanded) { this.collapse(item, true); return; }
      const top = this.tree.scrollTop;
      this.fillKids(item, nodes);
      this.setState(item, '');
      if (this.selected && !this.selected.li.isConnected) {
        const { kind, name } = this.selected.data;
        this.select(item.kids.find((k) => k.data.kind === kind && k.data.name === name) || item, false);
      }
      this.tree.scrollTop = top;
    } catch (e) {
      this.setState(item, 'error', e.message);
      this.showError(item, e.message);
    } finally { item.refreshing = false; }
  }

  // fillKids puts the nodes under an open item, in place of the old ones.
  fillKids(item, nodes) {
    item.group?.remove();
    item.columnText = null;
    item.kids = nodes.map((n) => this.item(n, item));
    item.group = h('ul', { role: 'group' }, item.kids.map((k) => k.li));
    if (!item.kids.length) item.group.append(h('li', { class: 'oe-none', role: 'none', text: t.oeNoItems, style: { paddingLeft: item.level * 16 + 22 + 'px' } }));
    item.li.append(item.group);
    this.applyFilter(item);
  }

  // ---- keyboard (WAI-ARIA tree) ----
  visible() {
    if (this.search.active) return this.search.items;
    const out = [];
    const walk = (it) => { if (it.li.hidden) return; out.push(it); if (it.expanded && it.kids) it.kids.forEach(walk); };
    this.servers.forEach(walk);
    return out;
  }

  onKey(e) {
    const it = this.selected;
    if (!it) return;
    const vis = this.visible();
    const i = vis.indexOf(it);
    let handled = true;
    switch (e.key) {
      case 'ArrowDown': if (vis[i + 1]) this.select(vis[i + 1]); break;
      case 'ArrowUp': if (vis[i - 1]) this.select(vis[i - 1]); break;
      case 'Home': this.select(vis[0]); break;
      case 'End': this.select(vis[vis.length - 1]); break;
      case 'ArrowRight':
        if (it.data.leaf) break;
        if (!it.expanded) this.expand(it); else if (it.kids?.length) this.select(it.kids[0]);
        break;
      case 'ArrowLeft':
        if (it.expanded) this.collapse(it); else if (it.parent && !it.hit) this.select(it.parent);
        break;
      case 'Enter': if (it.hit) this.search.show(it); else this.toggle(it); break;
      case 'ContextMenu': { const r = it.row.getBoundingClientRect(); this.menu(it, r.left + 24, r.bottom); break; }
      default:
        if (e.key === 'F10' && e.shiftKey) { const r = it.row.getBoundingClientRect(); this.menu(it, r.left + 24, r.bottom); }
        else handled = false;
    }
    if (handled) { e.preventDefault(); e.stopPropagation(); }
  }

  // ---- context menu ----
  menu(item, x, y) {
    this.closeMenu();
    const d = item.data;
    const profile = item.server.profile;
    const items = [];
    if (item.hit?.path) items.push([t.oeShowInTree, () => this.search.show(item)], null);
    // What is done to a whole database is below Tasks, as in SSMS.
    const tasks = [];
    const task = (label, run) => {
      if (!tasks.length) items.push([t.tasks, tasks]);
      tasks.push([label, run]);
    };
    const maintenance = (label, dialog) => { if (item.server.caps?.features?.maintenance) task(label, () => dialog(this.taskPlace(item))); };
    const keeper = (label, run) => { if (item.server.caps?.features?.maintenance) items.push([label, run]); };
    for (const a of d.actions || []) {
      switch (a) {
        case 'query.new': items.push([t.newQuery, () => this.onNewQuery(profile, d.db || null)]); break;
        case 'activity.open': items.push([t.activityMonitor, () => this.onActivity(profile)]); break;
        case 'task.backup': maintenance(t.mt.backup.menu, backupDialog); break;
        case 'restore.open':
          if (d.kind === 'databases') keeper(t.rs.menu, () => restoreDialog(this.taskPlace(item)));
          else maintenance(t.rs.menu, restoreDialog);
          break;
        case 'database.drop': keeper(t.dd.menu, () => this.editPrincipal(item, dropDatabaseDialog)); break;
        case 'task.checkdb': maintenance(t.mt.checkMenu, checkDBDialog); break;
        case 'task.indexes': maintenance(t.mt.indexes.menu, indexDialog); break;
        case 'task.cleanup': maintenance(t.mt.cleanup.menu, cleanupDialog); break;
        case 'script.select-top': items.push([t.selectTop, () => this.runScript(item, 'select-top')]); break;
        case 'script.index-list': items.push([t.listIndexes, () => this.runScript(item, 'index-list')]); break;
        case 'data.edit': items.push([t.editTop, () => this.onEditTop(profile, d.db, { id: d.id, schema: d.schema, name: d.name })]); break;
        case 'script.as': items.push([t.scriptAs(d.type || t.objectWordDefault), this.scriptMenu(item)]); break;
        case 'script.database':
          task(t.generateScripts, () => this.generate(item));
          break;
        case 'copy.name': items.push([t.copyName, () => copyText(d.copy)]); break;
        case 'operator.new': keeper(t.op.menuNew, () => this.editOperator(item)); break;
        case 'operator.open': keeper(t.op.menuEdit, () => this.editOperator(item)); break;
        case 'operator.delete': keeper(t.delete, () => this.deleteOperator(item)); break;
        case 'job.new': keeper(t.job.menuNew, () => this.agentJob(item, 'edit')); break;
        case 'job.open': keeper(t.op.menuEdit, () => this.agentJob(item, 'edit')); break;
        case 'job.history': keeper(t.job.menuHistory, () => this.agentJob(item, 'history')); break;
        case 'job.start': keeper(t.job.start, () => this.agentJob(item, 'start')); break;
        case 'job.stop': keeper(t.job.stop, () => this.agentJob(item, 'stop')); break;
        case 'job.enable': keeper(t.job.enable, () => this.agentJob(item, 'enable')); break;
        case 'job.disable': keeper(t.job.disable, () => this.agentJob(item, 'disable')); break;
        case 'job.delete': keeper(t.deleteMenu, () => this.agentJob(item, 'delete')); break;
        case 'login.new': keeper(t.sec.newLogin, () => this.editPrincipal(item, loginDialog)); break;
        case 'user.new': keeper(t.sec.newUser, () => this.editPrincipal(item, userDialog)); break;
        case 'login.open': keeper(t.op.menuEdit, () => this.editPrincipal(item, loginDialog)); break;
        case 'user.open': keeper(t.op.menuEdit, () => this.editPrincipal(item, userDialog)); break;
        case 'login.delete': case 'user.delete': keeper(t.deleteMenu, () => this.editPrincipal(item, dropDialog)); break;
        case 'mail.open': items.push([t.mail.menu, () => this.setUpMail(item)]); break;
        case 'ag.dashboard': if (item.server.caps?.features?.activity) items.push([t.ag.menu, () => this.onAvailability(profile, d.name)]); break;
        case 'ag.failover': keeper(t.fo.menu, () => this.failover(profile, d.name)); break;
        case 'ag.listener': keeper(t.agl.menu, () => this.addListener(profile, d.name)); break;
        case 'ag.delete': keeper(t.fo.delete.menu, () => this.deleteGroup(profile, d.name)); break;
        case 'ag.new': keeper(t.agn.menu, () => this.newGroup(item)); break;
        case 'ag.props': keeper(t.agp.menu, () => this.groupProps(profile, d.name).catch((e) => this.showError(item, e.message))); break;
        case 'plan.new': items.push([t.mp.menuNew, () => this.onPlan(profile, null)]); break;
        case 'plan.open': items.push([t.mp.menuOpen, () => this.onPlan(profile, d.name)]); break;
        case 'plan.delete': items.push([t.delete, () => this.deletePlan(item)]); break;
        case 'diagram.new': items.push([t.dgNew, () => this.onDiagram(profile, d.db, null)]); break;
        case 'diagram.open': items.push([t.dgOpen, () => this.onDiagram(profile, d.db, { id: d.id, name: d.name })]); break;
        case 'diagram.delete': items.push([t.delete, () => this.deleteDiagram(item)]); break;
      }
    }
    if (this.canFilter(item)) items.push([t.oeFilter, () => this.openFilter(item)]);
    if (item.filter) items.push([t.oeRemoveFilter, () => this.clearFilter(item)]);
    if (!item.hit && (!d.leaf || item.parent)) items.push([t.refresh, () => this.refresh(item)]);
    if (!item.parent) items.push([t.disconnect, () => this.disconnect(item)]);
    if (!items.length) return;
    this.openedMenu = openMenu(items, x, y, () => item.li.focus());
  }

  closeMenu() { this.openedMenu?.close(); this.openedMenu = null; }

  // The Script As menu: the engine lists the kinds, each goes to a new
  // query window, a file or the clipboard, as in SSMS.
  scriptMenu(item) {
    const kinds = item.data.scripts || [];
    const items = [];
    kinds.forEach((kind, i) => {
      // SSMS separates the DDL scripts from the data scripts.
      if (i && ddlScripts.has(kinds[i - 1]) && !ddlScripts.has(kind)) items.push(null);
      items.push([t.scriptKinds[kind] || kind, [
        [t.scriptWindow, () => this.script(item, kind, 'window')],
        [t.scriptFile, () => this.script(item, kind, 'file')],
        [t.scriptClipboard, () => this.script(item, kind, 'clipboard')],
      ]]);
    });
    return items;
  }

  // agentServers are those whose own scheduler can run tasks (ADR-0019).
  agentServers() {
    return this.own().filter((s) => s.caps?.features?.maintenance && s.caps.features.agent)
      .map((s) => ({ profile: s.profile, server: s.serverInfo.serverName, call: (name, data) => this.call(s.profile, name, '', data) }));
  }

  // taskPlace is where the dialog of a maintenance task runs.
  taskPlace(item) { return this.placeOf(item.server, item.data.kind === 'database' ? item.data.name : null); }

  placeOf(server, db) {
    const { profile } = server;
    return { db, env: envOf(profile), features: server.caps.features,
      call: (name, data) => this.call(profile, name, '', data),
      // The databases as the tree has them, the system ones first.
      names: async () => (await Promise.all(['sysdatabases', 'databases'].map((kind) => this.children(server, { kind })))).flat().filter((n) => n.kind === 'database').map((n) => n.name),
      onScript: (text) => this.onScript(profile, text), onJob: (job) => this.onJob(job) };
  }

  // generate scripts a whole database; auto starts at once (see generate.js).
  generate(item, auto) {
    const { profile } = item.server, db = item.data.name;
    generateDialog({ db, auto,
      call: (name, data, onProgress) => this.call(profile, name, db, data, onProgress),
      onScript: (text) => this.onScript(profile, text) });
  }

  async script(item, kind, to) {
    const d = item.data;
    // CREATE of a database is everything in it: show the progress.
    if (d.kind === 'database' && kind !== 'drop') { this.generate(item, { drop: kind === 'drop-create', to }); return; }
    try {
      const text = await this.request(item.server, 'oe-script', d, { script: kind });
      if (to === 'clipboard') {
        try { await copyText(text); } catch { throw new Error(t.noClipboard); }
        this.showNote(item, t.scriptCopied);
      } else if (to === 'file') {
        saveText([d.schema, d.name, (d.type || '').replaceAll(' ', ''), 'sql'].filter(Boolean).join('.'), text);
      } else {
        this.onScript(item.server.profile, text);
      }
    } catch (e) {
      this.showError(item, e.message);
    }
  }

  showNote(item, text) {
    this.say('oe-note', 'status', text, 4000);
  }

  // runScript opens a script of the server in a new tab and runs it.
  async runScript(item, script) {
    const d = item.data;
    try {
      const text = await this.request(item.server, 'oe-script', d, { script });
      this.onRunScript(item.server.profile, d.db, text);
    } catch (e) {
      this.showError(item, e.message);
    }
  }
}
