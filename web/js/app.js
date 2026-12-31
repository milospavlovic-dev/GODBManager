import { askDialog } from './ui/ask-dialog.js';
import { envOf, envBadge, onEnv } from './core/env.js';
import { historyDialog, keepClosed } from './features/history/history.js';
import { pickFiles, droppedFiles } from './features/query/files.js';
import { h } from './core/dom.js';
import { claimWindow } from './core/windows.js';
import { api, setCSRF, onUnauthorized } from './core/api.js';
import { QuerySocket } from './core/ws.js';
import { t } from './i18n/en.js';
import { connectDialog } from './features/connect/dialog.js';
import { QueryTab } from './features/query/tab.js';
import { ObjectExplorer } from './features/explorer/explorer.js';
import { DiagramTab } from './features/diagram/diagram.js';
import { DataTab } from './features/data/data.js';
import { DocumentTab } from './features/document/document.js';
import { isPlan } from './features/document/format.js';
import { copyText } from './core/clipboard.js';
import { AvailabilityTab } from './features/availability/availability.js';
import { ActivityTab } from './features/activity/activity.js';
import { MaintenancePlanTab } from './features/maintenance/plan-tab.js';
import { JobsTab } from './features/jobs/jobs-tab.js';
import { jobWatch } from './features/jobs/watch.js';
import { PlanTab } from './features/plan/plan-tab.js';
import { sure, tell } from './ui/sure.js';

const root = document.getElementById('app');

// ---- Theme (follows the system unless chosen) ----
const savedTheme = localStorage.getItem('godbm.theme');
if (savedTheme) document.documentElement.dataset.theme = savedTheme;
function toggleTheme() {
  const cur = document.documentElement.dataset.theme;
  const dark = cur ? cur === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches;
  const next = dark ? 'light' : 'dark';
  document.documentElement.dataset.theme = next;
  localStorage.setItem('godbm.theme', next);
}

// Reload keys never reload the page: that would end every tab's session.
// F5 is Execute, or Refresh in Object Explorer; Ctrl+R shows and hides the
// results, Ctrl+Shift+R refreshes IntelliSense. In a dialog or a menu they do nothing. The capture phase sees
// the keys before any control that keeps them for itself.
document.addEventListener('keydown', (e) => {
  if (e.key !== 'F5' && !((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'r')) return;
  e.preventDefault();
  if (document.querySelector('dialog[open], .menu')) e.stopPropagation();
}, true);

async function main() {
  // Said only when it takes long enough to be noticed.
  const slow = setTimeout(() => root.replaceChildren(h('div', { class: 'start-page' }, h('p', { class: 'muted', role: 'status', text: t.starting }))), 400);
  let state;
  try { state = await api('GET', '/api/state'); } finally { clearTimeout(slow); }
  // The link printed at startup lets a new browser in, once (local mode).
  const link = /^#open=(.+)$/.exec(location.hash);
  if (link) history.replaceState(null, '', location.pathname);
  let error = '';
  if (link && state.mode === 'local' && !state.ready) {
    try { state = await api('POST', '/api/open', { token: link[1] }); } catch (ex) { error = ex.message; }
  }
  let first = null;
  if (!state.ready) {
    if (state.mode === 'local') { linkPage(error); return; }
    // Over the network, connecting to SQL Server is the way in.
    root.replaceChildren(h('div', { class: 'start-page' }));
    first = await connectDialog({ required: true });
    state = first.state;
  }
  setCSRF(state.csrf);
  onUnauthorized(sessionGone);
  adoptOldKey('godbm.tabs', 'godbm.tabs.'); // before claimWindow, which takes the tabs over
  shell(state, first, await claimWindow());
}

function linkPage(error) {
  // Pasting the link into this tab changes only the hash, which does not
  // load the page again by itself.
  addEventListener('hashchange', () => { if (location.hash.startsWith('#open=')) location.reload(); });
  root.replaceChildren(h('div', { class: 'start-page' }, h('div', { class: 'start-card' },
    h('h1', {}, h('img', { src: 'icon.svg', alt: '', width: 40, height: 40 }), 'GODBManager'),
    error ? h('p', { class: 'form-error', role: 'alert', text: error }) : null,
    h('p', { text: t.linkIntro }),
    h('p', { class: 'muted', text: t.linkWhere }))));
}

// notify shows a bar above the application with one button. The page is
// never reloaded without the user.
function notify(text, button, fn) {
  if (document.querySelector('.app-notice')?.dataset.text === text) return;
  document.querySelector('.app-notice')?.remove();
  root.prepend(h('div', { class: 'app-notice', role: 'alert', 'data-text': text }, h('span', { text }), h('button', { class: 'primary', text: button, onclick: fn })));
}

// The session is gone. Tabs and scripts are kept in localStorage and come
// back after connecting again; what is unsaved can still be copied.
let leaving = false;
let ended = false;
let atRisk = () => [];
function sessionGone() { ended = true; notify(t.sessionEnded, t.connectAgain, reloadPage); }

async function reloadPage() {
  const list = atRisk();
  if (list.length && !await sure('reload', t.confirmReload(list))) return;
  leaving = true;
  location.reload();
}

// Before ADR-0016 these keys ended with the id of the application account.
function adoptOldKey(key, prefix) {
  if (localStorage.getItem(key) !== null) return;
  const old = Object.keys(localStorage).find((k) => k.startsWith(prefix) && /^[0-9a-f]{24}$/.test(k.slice(prefix.length)));
  if (!old) return;
  localStorage.setItem(key, localStorage.getItem(old));
  localStorage.removeItem(old);
}

// first is the connection just made in the Connect dialog, if any.
function shell(state, first, { key: storeKey, saved, isNew }) {
  const oeKey = 'godbm.oe.servers';
  // sessionStorage lives as long as the browser tab: a reload goes on with
  // its connections, a new window starts with Connect to Server, like SSMS.
  const openKey = 'godbm.open';
  if (isNew) sessionStorage.removeItem(openKey); // a duplicated browser tab has it
  const isReload = sessionStorage.getItem(openKey) === '1';
  adoptOldKey(oeKey, 'godbm.oe.');
  const tabs = [];
  let active = null;
  let last = saved?.last; // the connection used last, offered in the Connect dialog
  let counter = 0;

  // ---- Toolbar, tab strip, workspace host, status bar ----
  const btnNew = h('button', { title: t.newQueryTitle, text: '+ ' + t.newQuery, onclick: () => newQuery() });
  const btnConnect = h('button', { title: t.connectTitle, text: '⇄ ' + t.connectEllipsis, onclick: () => changeConnection() });
  const btnOpen = h('button', { title: t.openFileTitle, text: t.openFile, onclick: () => openFiles(pickFiles()) });
  const btnSave = h('button', { title: t.saveFileTitle, text: t.saveFile, onclick: () => active?.save?.() });
  const btnHistory = h('button', { title: t.historyTitle, text: t.historyShort, onclick: () => openHistory() });
  const btnJobs = h('button', { title: t.jobsTitle, text: t.jobs, onclick: () => openJobs() });
  const dbSelect = h('select', { class: 'db-list', title: t.databaseTitle, 'aria-label': t.databaseTitle });
  dbSelect.addEventListener('change', () => { active?.useDatabase(dbSelect.value); active?.editor.focus(); });
  dbSelect.addEventListener('pointerdown', () => active?.checkNames?.());
  const btnParse = h('button', { title: t.parseTitle, text: '✓ ' + t.parse, onclick: () => active?.execute('parse') });
  const btnExec = h('button', { class: 'primary', title: t.executeTitle, text: '▶ ' + t.execute, onclick: () => active?.execute() });
  const btnCancel = h('button', { title: t.cancelTitle, text: '■ ' + t.cancel, onclick: () => active?.cancel() });
  const btnEstimated = h('button', { title: t.estimatedPlanTitle, text: t.estimatedPlan, onclick: () => active?.execute('estimated') });
  const btnActual = h('button', { class: 'toggle', title: t.actualPlanTitle, text: t.actualPlan, 'aria-pressed': 'false', onclick: () => active?.toggleActualPlan() });
  const dbLabel = h('span', { class: 'db' });
  // In local mode there is nothing to log out of, as in SSMS.
  const btnLogout = state.mode === 'network' ? h('button', { title: t.logOutTitle, text: t.logOut, onclick: logout }) : null;
  const toolbar = h('header', { class: 'toolbar' }, btnConnect, btnNew, btnOpen, btnSave, btnHistory, btnJobs, dbSelect, btnExec, btnCancel, btnParse, btnEstimated, btnActual, dbLabel, h('span', { class: 'spacer' }),
    btnLogout, h('button', { title: t.theme, text: '◐', onclick: toggleTheme }));
  const strip = h('nav', { class: 'tabstrip', role: 'tablist' });
  const host = h('main', { class: 'host' });
  // Without tabs there is only Object Explorer, as in SSMS.
  const noTabs = h('div', { class: 'no-tabs', hidden: true }, h('p', { class: 'muted', text: t.noTabs }),
    h('button', { title: t.newQueryTitle, text: '+ ' + t.newQuery, onclick: () => newQuery() }));
  host.append(noTabs);
  const side = h('aside', { class: 'explorer', 'aria-label': t.objectExplorer });
  const vsplit = h('div', { class: 'vsplit', role: 'separator', 'aria-orientation': 'vertical', tabindex: '0' });
  const savedWidth = parseInt(localStorage.getItem('godbm.oe.width'), 10);
  if (savedWidth) side.style.flexBasis = savedWidth + 'px';
  if (localStorage.getItem('godbm.oe.hidden') === '1') { side.hidden = true; vsplit.hidden = true; }
  vsplit.addEventListener('pointerdown', (e) => {
    vsplit.setPointerCapture(e.pointerId);
    const x0 = e.clientX, w0 = side.getBoundingClientRect().width;
    const move = (ev) => { side.style.flexBasis = Math.min(Math.max(160, w0 + ev.clientX - x0), innerWidth * 0.7) + 'px'; };
    const up = () => {
      vsplit.removeEventListener('pointermove', move); vsplit.removeEventListener('pointerup', up);
      localStorage.setItem('godbm.oe.width', Math.round(side.getBoundingClientRect().width));
    };
    vsplit.addEventListener('pointermove', move);
    vsplit.addEventListener('pointerup', up);
  });
  function toggleExplorer() {
    side.hidden = !side.hidden;
    vsplit.hidden = side.hidden;
    localStorage.setItem('godbm.oe.hidden', side.hidden ? '1' : '0');
    if (!side.hidden) explorer.tree.focus();
  }
  const stState = h('span', { class: 'state' });
  const stNames = h('button', { class: 'st-names', hidden: true, onclick: () => active?.refreshNames?.() });
  const stServer = h('span');
  const stOptions = h('button', { class: 'st-options', hidden: true, onclick: () => active?.editOptions?.() });
  const stEnv = h('span', { class: 'st-env' });
  const stLogin = h('span');
  const stDb = h('span');
  const stTime = h('span');
  const stRows = h('span');
  // The version of this page: after an update it is the old one until the
  // page is loaded again. The build also tells two builds of a version apart.
  const stVersion = h('button', { class: 'st-version', text: `GODBManager ${state.version}`, title: t.versionTitle, onclick: () =>
    copyText(`GODBManager ${state.build}`).then(() => { stVersion.textContent = t.versionCopied; }, () => { stVersion.textContent = state.build; })
      .then(() => setTimeout(() => { stVersion.textContent = `GODBManager ${state.version}`; }, 2000)) });
  const status = h('footer', { class: 'statusbar' }, stEnv, stState, stOptions, stNames, stServer, stLogin, stDb, stTime, stRows, stVersion);
  root.replaceChildren(h('div', { class: 'app' }, toolbar,
    h('div', { class: 'body' }, side, vsplit, h('div', { class: 'maincol' }, strip, host)), status));

  // After a server restart a local browser gets a new session at once, with a
  // new CSRF token; over the network the user has to connect again.
  function checkSession() {
    api('GET', '/api/state').then((st) => {
      if (!st.ready) { sessionGone(); return; }
      setCSRF(st.csrf);
      if (st.build !== state.build && !ended) notify(t.newVersion, t.reload, reloadPage);
    }).catch(() => {});
  }

  const sock = new QuerySocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/ws/query');
  sock.onState = (s) => {
    if (s === 'closed') {
      tabs.forEach((tb) => tb.lost());
      checkSession();
    }
    refresh();
  };
  sock.onReconnect = () => {
    checkSession(); // the check on close may have found the server still down
    tabs.forEach((tb) => { if (tb.wanted && tb.open) tb.open(tb.profile, null, tb.database); });
    explorer.reconnectAll();
  };

  const explorer = new ObjectExplorer(side, {
    sock, storeKey: oeKey, reconnect: isReload,
    connectDialog: (o) => (o?.askPasswordFor ? askPassword(o.askPasswordFor) : connectDialog(o)),
    onNewQuery: (profile, database) => {
      const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text: '' });
      tab.open(profile, null, database);
    },
    onScript: (profile, text) => {
      const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text });
      tab.open(profile);
    },
    onDiagram: (profile, db, diagram) => {
      const open = tabs.find((tb) => tb.kind === 'diagram' && diagram && tb.profile === profile && tb.db === db && tb.diagramId === diagram.id);
      if (open) { activate(open); return; }
      const tab = new DiagramTab({
        id: nextId(), profile, db, diagram, serverName: explorer.serverName(profile),
        call: (name, data) => explorer.call(profile, name, db, data),
        onChange, onSaved: (tb) => explorer.refreshDiagrams(tb.profile, tb.db),
      });
      tabs.push(tab);
      host.append(tab.el);
      activate(tab);
    },
    onEditTop: (profile, db, table) => {
      const open = tabs.find((tb) => tb.kind === 'data' && tb.profile === profile && tb.db === db && tb.table.id === table.id);
      if (open) { activate(open); return; }
      const tab = new DataTab({
        id: nextId(), profile, db, table, serverName: explorer.serverName(profile),
        call: (name, data) => explorer.call(profile, name, db, data),
        onChange,
        onScript: (p, text) => { const q = addTab({ id: nextId(), n: counter + 1, profile: null, text }); q.open(p); },
      });
      tabs.push(tab);
      host.append(tab.el);
      activate(tab);
    },
    onActivity: openActivity,
    onPlan: (profile, planId) => {
      const open = planId && tabs.find((tb) => tb.kind === 'maintenance-plan' && tb.profile === profile && tb.plan?.id === planId);
      if (open) { activate(open); return; }
      addOther(new MaintenancePlanTab({
        id: nextId(), profile, planId, serverName: explorer.serverName(profile), onChange,
        // Asked for each time: the server can be connected again meanwhile.
        place: () => explorer.placeOf(explorer.servers.get(profile), null),
        onSaved: () => explorer.refreshFolder(profile, 'plans'),
      }));
    },
    onAvailability: (profile, group) => {
      const open = tabs.find((tb) => tb.kind === 'availability' && tb.profile === profile && tb.group === group);
      if (open) { activate(open); return; }
      addOther(new AvailabilityTab({ id: nextId(), profile, group, serverName: explorer.serverName(profile), onChange,
        onFailover: (primary) => explorer.failover(profile, group, primary), onRead: () => explorer.readRoles(),
        onProps: (primary) => explorer.groupProps(profile, group, primary),
        onRescue: (mode, id, only) => explorer.rescue(profile, group, mode, id, only),
        call: (name, data) => explorer.call(profile, name, '', data) }));
    },
    onFailedOver: (group) => tabs.forEach((tb) => { if (tb.kind === 'availability' && tb.group === group) tb.poll(); }),
    onJob: (job) => openJobs().show(job.id),
    onConnected: () => {
      sessionStorage.setItem(openKey, '1'); // a reload brings the servers back, with or without tabs
      jobWatch.poll();
    },
    onRunScript: (profile, database, script) => {
      const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text: script });
      tab.autoRun = true;
      tab.open(profile, null, database);
    },
  });
  sock.on('*', () => {});

  // The browser keeps about 5 MB for all tabs. A script over this size is
  // not kept, so that it cannot push out the others; a reload warns about it.
  const maxKept = 1 << 20;
  const tooBig = (tb) => !tb.kind && tb.editor.getValue().length > maxKept;

  // keptFile is what a reload needs to know about the file of a tab. The
  // way to write to it is lost then, so the next Save asks for the place. A
  // script that is not kept must not be saved over its file.
  const keptFile = (tb) => (tb.file && !tooBig(tb) ? { name: tb.file.name, encoding: tb.file.encoding, crlf: tb.file.crlf, changed: tb.changed } : undefined);

  let notKept = false; // the browser has no room for the tabs
  function persist() {
    if (tabs.some((tb) => tb.wanted)) sessionStorage.setItem(openKey, '1');
    if (active?.profile) last = active.profile;
    const state = JSON.stringify({
      last, active: active?.id, at: Date.now(),
      tabs: tabs.filter((tb) => !tb.kind).map((tb) => ({ id: tb.id, n: tb.n, profile: tb.profile, connected: tb.wanted, database: tb.session?.database || tb.database, file: keptFile(tb), options: tb.options, text: tooBig(tb) ? t.scriptNotKept : tb.editor.getValue() })),
    });
    try { localStorage.setItem(storeKey, state); notKept = false; } catch { notKept = true; } // a reload warns
  }

  function onChange(tab, what) {
    if (what === 'text' || what === 'profile') persist();
    renderStrip();
    if (tab === active) refresh();
  }

  // A script from a tab (Missing Index Details) opens in a new tab on the
  // same connection.
  function onOpenScript(from, text) {
    const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text });
    if (from.profile) tab.open(from.profile, null, from.session?.database || from.db);
  }

  function addOther(tab) {
    tabs.push(tab);
    host.append(tab.el);
    activate(tab);
  }

  // onOpenValue shows a value of a result, or the XML of a plan, in a tab.
  // It keeps the connection it came from for the next New Query.
  function onOpenValue(from, { name, text, kind, plan, whole }) {
    const at = { id: nextId(), profile: from.profile, db: from.session?.database || from.db, name, onChange };
    if (plan) openPlan({ ...at, xml: text });
    else addOther(new DocumentTab({ ...at, text, kind, whole }));
  }

  function openPlan(args) {
    addOther(new PlanTab({ ...args, onChange, onOpenScript, onShowXml: (tab, text, n) => onOpenValue(tab, { name: t.planXmlName(n), text, kind: 'xml' }) }));
  }

  // openJobs shows the background jobs in their one tab.
  function openJobs() {
    let tab = tabs.find((tb) => tb.kind === 'jobs');
    if (tab) { activate(tab); return tab; }
    tab = new JobsTab({
      id: nextId(), onChange,
      onScript: (p, text) => { const q = addTab({ id: nextId(), n: counter + 1, profile: null, text }); if (p) q.open(p); },
    });
    addOther(tab);
    return tab;
  }
  jobWatch.on(() => {
    const n = jobWatch.running.length;
    btnJobs.textContent = t.jobs + (n ? ` (${n})` : '') + (jobWatch.unseen ? (jobWatch.unseen === 'ok' ? ' ✓' : ' ✕') : '');
    btnJobs.className = n ? 'jobs-on' : jobWatch.unseen ? 'jobs-' + jobWatch.unseen : '';
  });
  jobWatch.agents = () => explorer.agentServers();
  jobWatch.poll();

  // openActivity shows Activity Monitor of a server, one tab for each.
  function openActivity(profile) {
    const open = tabs.find((tb) => tb.kind === 'activity' && tb.profile === profile);
    if (open) { activate(open); return; }
    addOther(new ActivityTab({
      id: nextId(), profile, serverName: explorer.serverName(profile), caps: explorer.capsOf(profile),
      call: (name, data) => explorer.call(profile, name, '', data),
      onChange, onOpenValue,
      onScript: (p, text) => { const q = addTab({ id: nextId(), n: counter + 1, profile: null, text }); q.open(p); },
    }));
  }

  // The tabs of one connection and the explorer ask for its password at the
  // same time. They get one dialog and share the answer.
  const asking = new Map();
  function askPassword(profile) {
    if (!asking.has(profile)) asking.set(profile, connectDialog({ askPasswordFor: profile }).finally(() => asking.delete(profile)));
    return asking.get(profile);
  }

  async function onNeedPassword(tab) {
    const first = !asking.has(tab.profile), r = await askPassword(tab.profile);
    if (!r || !tabs.includes(tab)) return;
    // Another connection was chosen there: that was for one tab.
    if (first || r.profile.id === tab.profile) await useConnection(tab, r, true);
  }

  // A tab that cannot connect opens the dialog on its connection with the
  // error, so the settings can be fixed (one dialog at a time).
  let fixing = false;
  async function onConnectFailed(tab, error) {
    if (fixing) return;
    fixing = true;
    try {
      const r = await connectDialog({ selectId: tab.profile, error });
      if (r) await useConnection(tab, r, true);
    } finally { fixing = false; }
  }

  // connected: false keeps the profile as the last one used, not connected.
  function addTab({ id, n, profile, text, file, database, options, connected = true }) {
    counter = Math.max(counter, n);
    const tab = new QueryTab({ id, n, profile, text, file, sock, onChange, onNeedPassword, onConnectFailed, onOpenScript, onOpenValue, options });
    tab.database = database || null;
    tabs.push(tab);
    host.append(tab.el);
    if (profile && connected) tab.open(profile, null, tab.database);
    activate(tab);
    return tab;
  }

  function activate(tab) {
    active = tab;
    tabs.forEach((tb) => tb.el.classList.toggle('active', tb === tab));
    renderStrip();
    strip.querySelector('.stab.active')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    refresh();
    persist();
    tab.checkNames?.();
    if (tab.focus) tab.focus(); else tab.editor.focus();
  }

  async function closeTab(tab) {
    const env = envOf(tab.profile);
    if (tab.running && !await sure('closeAnyway', t.confirmCloseRunning, env)) return;
    if (tab.dirty && !await sure('closeAnyway', tab.confirmClose, env)) return;
    if (tab.closeWarning && !await sure('closeAnyway', tab.closeWarning, env)) return;
    if (!tabs.includes(tab)) return;
    const left = tab.leftText;
    if (left) keepClosed(left);
    tab.close();
    tab.el.remove();
    tabs.splice(tabs.indexOf(tab), 1);
    if (active === tab) active = null;
    if (tabs.length === 0) { showNoTabs(tab.profile); return; }
    activate(active || tabs[tabs.length - 1]);
  }

  function showNoTabs(profile) {
    active = null;
    renderStrip();
    refresh();
    persist();
    if (side.hidden || !explorer.focus(profile)) noTabs.querySelector('button').focus();
  }

  function renderStrip() {
    strip.hidden = tabs.length === 0;
    noTabs.hidden = !strip.hidden;
    strip.replaceChildren(...tabs.map((tb) => h('div', {
      class: 'stab' + (tb === active ? ' active' : '') + (tb.running ? ' running' : '') + envClass(tb), role: 'tab',
      'aria-selected': String(tb === active), title: tb.title,
    },
    envOf(tb.profile) === 'prod' ? envBadge(tb.profile, true) : null,
    h('button', { class: 'stab-name', onclick: () => activate(tb) }, h('span', { text: tb.shortTitle || tb.title }), tb.who ? h('small', { text: `(${tb.who})` }) : null),
    h('button', { class: 'stab-close', 'aria-label': t.closeTab, title: t.closeTab, text: '×', onclick: () => closeTab(tb) }))));
  }

  // A tab that is not connected runs nothing, so it has no color.
  const envClass = (tb) => { const e = tb && (tb.wanted || tb.kind) && envOf(tb.envProfile || tb.profile); return e ? ' has-env env-' + e : ''; };
  onEnv(() => { renderStrip(); refresh(); });

  function refresh() {
    const tb = active;
    const st = tb ? tb.status : { text: '', kind: '' };
    stState.textContent = st.text;
    status.className = 'statusbar ' + st.kind + envClass(tb);
    stEnv.replaceChildren(...[tb && envBadge(tb.envProfile || tb.profile, true)].filter(Boolean));
    const s = tb?.session;
    const ns = tb?.namesState;
    stNames.hidden = !ns;
    if (ns) {
      stNames.className = 'st-names ' + ns.kind;
      stNames.textContent = t.namesState[ns.kind];
      stNames.title = t.namesTitle(ns, s.database);
    }
    const other = tb?.otherOptions || [];
    stOptions.hidden = !other.length;
    stOptions.textContent = t.qoMark(other);
    stOptions.title = t.qoMarkTitle(other);
    stServer.textContent = s ? `${s.server.serverName} (${s.server.version})` : '';
    stLogin.textContent = s ? `${s.server.login} (${s.spid})` : '';
    stDb.textContent = s ? s.database : '';
    dbLabel.textContent = s ? s.name : tb?.label || (tb && !tb.wanted ? t.notConnected : '');
    stRows.textContent = tb ? t.rows(tb.totalRows) : '';
    btnExec.disabled = !s || tb.running;
    btnCancel.disabled = !tb?.running || tb.caps?.features?.cancel === false;
    btnEstimated.disabled = !tb?.canPlan || tb.running;
    btnActual.disabled = !tb?.canPlan;
    btnActual.setAttribute('aria-pressed', String(!!tb?.actualPlan));
    btnParse.disabled = !tb?.canParse || tb.running;
    btnSave.disabled = !tb?.save;
    renderDatabases(tb);
    updateTime();
  }

  let dbShown = '';
  function renderDatabases(tb) {
    dbSelect.hidden = !(tb?.session && tb.caps?.features?.databases);
    if (dbSelect.hidden) { dbShown = ''; return; }
    const now = tb.session.database;
    const key = now + '\n' + (tb.names?.list || '');
    if (dbShown !== key) {
      dbShown = key;
      const list = tb.databases;
      if (!list.includes(now)) list.unshift(now);
      dbSelect.replaceChildren(...list.map((name) => h('option', { value: name, text: name })));
    }
    dbSelect.value = now;
    dbSelect.disabled = !tb.canSwitch;
  }

  // openFiles opens files in new tabs on the connection of the active tab.
  async function openFiles(reading) {
    let list;
    try { list = await reading; } catch (e) { await tell(t.fileOpenTitle, t.fileOpenFailed(e.message)); return; }
    const from = active;
    const tree = from ? null : explorer.place();
    const profile = from ? (from.wanted || from.kind ? from.profile : null) : tree?.profile;
    const database = from ? from.session?.database || from.db || null : tree?.db;
    for (const { text, file, ansi } of list) {
      const same = file.handle && await findOpen(file.handle);
      if (same) { activate(same); continue; }
      if (/\.sqlplan$/i.test(file.name) || isPlan(text)) { openPlan({ id: nextId(), profile, db: database, name: file.name, xml: text, file }); continue; }
      const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text, file });
      if (ansi) tab.appendMessage(t.fileAnsi(file.name));
      if (profile) tab.open(profile, null, database);
    }
  }

  // openHistory opens a script from the history on the connection it was run on.
  async function openHistory() {
    const e = await historyDialog();
    if (!e) { active?.focus?.() ?? active?.editor?.focus(); return; }
    const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text: e.sql });
    if (e.profile) tab.open(e.profile, null, e.database || null);
  }

  async function findOpen(handle) {
    for (const tb of tabs) if (tb.file?.handle && await tb.file.handle.isSameEntry(handle)) return tb;
    return null;
  }

  // A file dropped anywhere opens in a tab. Without this the browser would
  // leave the page for the file and end every session.
  const hasFiles = (e) => e.dataTransfer?.types.includes('Files');
  addEventListener('dragover', (e) => { if (hasFiles(e)) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; } });
  addEventListener('drop', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    if (!document.querySelector('dialog[open]')) openFiles(droppedFiles(e));
  });

  function updateTime() {
    if (!active) { stTime.textContent = ''; return; }
    const secs = Math.floor(active.elapsedMs() / 1000);
    const p = (n) => String(n).padStart(2, '0');
    stTime.textContent = `${p(Math.floor(secs / 3600))}:${p(Math.floor(secs / 60) % 60)}:${p(secs % 60)}`;
  }
  setInterval(() => { if (active?.running) updateTime(); }, 1000);
  // Objects that others create or drop are found by a cheap check, now and
  // then and when the user comes back to the window (ADR-0008 §3).
  setInterval(() => { if (!document.hidden) active?.checkNames?.(); }, 30000);
  addEventListener('focus', () => active?.checkNames?.());

  function nextId() { return 't' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6); }

  // offered is the connection that the Connect dialog starts on.
  const offered = () => (active ? active.profile : explorer.current()?.profile) || last;

  // connectTree connects only Object Explorer, when there is no tab.
  function connectTree(r) {
    if (side.hidden) toggleExplorer(); // or nothing would show the new connection
    explorer.add(r.profile.id, r.password);
    explorer.focus(r.profile.id);
    last = r.profile.id;
    persist();
  }

  // New Query uses the active tab's connection, like SSMS, and without tabs
  // the one of Object Explorer; without any it asks for a connection first.
  async function newQuery() {
    const tree = active ? null : explorer.place();
    // A diagram or data tab gives its connection too.
    let profile = active ? (active.wanted || active.kind ? active.profile : null) : tree?.profile;
    let password = null;
    if (!profile) {
      const r = await connectDialog({ selectId: offered() });
      if (r) { profile = r.profile.id; password = r.password; }
    }
    const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text: '' });
    if (profile) {
      tab.open(profile, password, tree?.db);
      if (!explorer.has(profile)) explorer.add(profile, password);
    }
  }

  async function changeConnection() {
    const r = await connectDialog({ selectId: offered() });
    if (!r) return;
    if (active && !active.kind) { useConnection(active, r); return; }
    if (!active) { connectTree(r); return; }
    const tab = addTab({ id: nextId(), n: counter + 1, profile: null, text: '' });
    tab.open(r.profile.id, r.password);
    if (!explorer.has(r.profile.id)) explorer.add(r.profile.id, r.password);
  }

  // useConnection opens a tab on the connection the user chose in the dialog,
  // whatever the dialog was for. This is the only way from there to a tab:
  // one that belongs to another connection moves only when the user says so,
  // because its script would run as someone else, or on another server.
  // again: the tab's own connection comes back, in the database it was in.
  async function useConnection(tab, r, again = false) {
    const tree = () => { if (!explorer.has(r.profile.id)) explorer.add(r.profile.id, r.password); };
    if (tab.profile && tab.profile !== r.profile.id && (tab.wanted || tab.editor.getValue().trim())) {
      const s = tab.session, name = s?.name || t.useConnOther;
      const what = await askDialog({
        title: t.useConnTitle, env: envOf(tab.profile), cancelText: t.useConnNone,
        text: t.useConnText(tab.title, s && !name.includes(s.server.login) ? `${name} (${s.server.login})` : name, r.profile.name),
        buttons: [['new', t.useConnNew, 'primary'], ['this', t.useConnThis]],
      });
      if (what === 'new') addTab({ id: nextId(), n: counter + 1, profile: null, text: '' }).open(r.profile.id, r.password);
      if (what !== 'this') { tree(); return; }
    }
    const left = tab.running ? t.confirmLeaveRunning : tab.leaveWarning;
    if (left && !await sure('rollBack', left, envOf(tab.profile))) return;
    if (!tabs.includes(tab)) return;
    tab.open(r.profile.id, r.password, again && tab.profile === r.profile.id ? tab.database : null);
    tree();
  }

  async function logout() {
    const list = atRisk();
    if (list.length && !await sure('logOut', t.confirmLogout(list))) return;
    try { await api('POST', '/api/logout'); } catch { /* session may be gone */ }
    sessionStorage.removeItem(openKey);
    leaving = true;
    location.reload();
  }

  // ---- Shortcuts (SSMS) ----
  document.addEventListener('keydown', (e) => {
    const k = e.key.toLowerCase();
    if (document.querySelector('dialog[open]')) return;
    if (e.key === 'F5' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); active?.execute('parse'); }
    else if (e.key === 'F5' || ((e.ctrlKey || e.metaKey) && k === 'e')) { e.preventDefault(); active?.execute(); }
    else if ((e.altKey && e.key === 'Pause') || e.key === 'Cancel') { e.preventDefault(); active?.cancel(); }
    else if ((e.ctrlKey || e.metaKey) && e.shiftKey && k === 'r') { e.preventDefault(); active?.refreshNames?.(); }
    else if ((e.ctrlKey || e.metaKey) && k === 'r') { e.preventDefault(); active?.toggleResults(); }
    else if ((e.ctrlKey || e.metaKey) && e.shiftKey && !e.altKey && k === 'f') { e.preventDefault(); if (side.hidden) toggleExplorer(); explorer.search.focus(); }
    else if (e.altKey && !e.ctrlKey && !e.metaKey && k === 't') { e.preventDefault(); active?.toggleText?.(); }
    else if (e.altKey && k === 'n') { e.preventDefault(); newQuery(); }
    else if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && (k === 'f' || k === 'h') && active?.find) { e.preventDefault(); active.find.open(k === 'h'); }
    else if (e.key === 'F3' && active?.find) { e.preventDefault(); const dir = e.shiftKey ? -1 : 1; if (e.ctrlKey) active.find.goSelected(dir); else active.find.go(dir); }
    else if ((e.ctrlKey || e.metaKey) && e.altKey && k === 'h') { e.preventDefault(); openHistory(); }
    else if ((e.ctrlKey || e.metaKey) && e.altKey && k === 'a') {
      // As in SSMS, for the server selected in Object Explorer or of the tab.
      const profile = !active || side.contains(document.activeElement) ? explorer.selected?.server.profile : active?.profile;
      if (explorer.capsOf(profile)?.features?.activity) { e.preventDefault(); openActivity(profile); }
    }
    else if (e.key === 'F8') { e.preventDefault(); toggleExplorer(); }
    else if ((e.ctrlKey || e.metaKey) && k === 's') { e.preventDefault(); active?.save?.(e.shiftKey); }
    else if ((e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey && k === 'o') { e.preventDefault(); openFiles(pickFiles()); }
    else if ((e.ctrlKey || e.metaKey) && k === 'l') { e.preventDefault(); active?.execute('estimated'); }
    else if ((e.ctrlKey || e.metaKey) && k === 'm') { e.preventDefault(); active?.toggleActualPlan(); }
  });

  // What a reload would lose; scripts come back, these do not.
  atRisk = () => {
    const running = tabs.filter((tb) => tb.running), tran = tabs.filter((tb) => tb.openTran > 0), dirty = tabs.filter((tb) => tb.dirty || tooBig(tb));
    const lost = notKept ? tabs.filter((tb) => !tb.kind && !tooBig(tb) && tb.editor.getValue().trim()) : [];
    const names = (l) => l.map((tb) => tb.title);
    return [running.length && t.reloadRunning(running.length), tran.length && t.reloadTran(names(tran)), dirty.length && t.reloadDirty(names(dirty)), lost.length && t.reloadNotKept(names(lost))].filter(Boolean);
  };
  // The browser's own Reload button and closing the page ask too.
  addEventListener('beforeunload', (e) => { if (!leaving && atRisk().length) e.preventDefault(); });

  // ---- Restore tabs (recovery after reload) ----
  if (saved?.tabs?.length) {
    for (const s of saved.tabs) addTab(isReload ? s : { ...s, connected: false });
    activate(tabs.find((tb) => tb.id === saved.active) || tabs[0]);
  } else {
    showNoTabs();
  }
  if (!isReload || first) startConnection();

  // The scripts are back; ask where to connect. Tabs that used the chosen
  // connection connect again, the others stay not connected.
  async function startConnection() {
    const r = first || await connectDialog({ selectId: offered() });
    if (!r) return;
    if (!active) { connectTree(r); return; }
    const id = r.profile.id;
    if (!active.profile) active.profile = id;
    const mine = tabs.filter((tb) => !tb.kind && tb.profile === id && !tb.session);
    for (const tb of mine) tb.open(id, r.password, tb.database);
    explorer.add(id, r.password);
    if (mine.length === 0) useConnection(active, r);
  }
}

main().catch((e) => {
  root.replaceChildren(h('pre', { class: 'fatal', text: 'GODBManager could not start: ' + e.message }));
});
