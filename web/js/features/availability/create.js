import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

// createDialog is the wizard for a new availability group (ADR-0027): the
// servers, the databases, then the steps to look at before they are done.
// It opens at once, and the servers are asked meanwhile. call goes to the
// server that becomes the primary; onDone(group) comes when the group is made.
export function createDialog({ server, env, call, onScript, onDone }) {
  const W = t.agn, A = t.ag;
  let page = 0, choices = null, plan = null, asked = 0, busy = false, over = false, open = true;
  const name = h('input', { type: 'text', id: 'agn-name', autocomplete: 'off', spellcheck: 'false', maxlength: '128' });
  const servers = h('div'), dbs = h('div', { class: 'mt-list agn-dbs', role: 'group', 'aria-label': W.pages[1] });
  const warn = h('div', { class: 'rs-warn' }), steps = h('ol', { class: 'fo-steps' });
  const preview = h('pre', { class: 'dg-script mt-script', tabindex: '0', 'aria-label': t.mt.script });
  const status = h('div', { class: 'form-status', role: 'status' });
  const cluster = h('p', { class: 'muted' });
  let rows = [], boxes = [];
  const pages = [
    h('div', {}, h('p', { text: W.text(server) }), h('div', { class: 'agn-name' }, h('label', { for: 'agn-name', text: W.name }), name), cluster, servers, h('p', { class: 'muted', text: W.missing })),
    h('div', {}, h('p', { text: W.dbText }), dbs),
    h('div', {}, warn, h('h3', { text: t.fo.steps }), steps, h('h3', { text: t.mt.script }), preview),
  ];
  const head = h('ol', { class: 'agn-pages' }, W.pages.map((text) => h('li', { text })));
  const btnBack = h('button', { text: W.back, onclick: () => show(page - 1) });
  const btnNext = h('button', { class: 'primary', text: W.next, onclick: () => next() });
  const btnRun = h('button', { class: 'primary', text: W.run, onclick: run });
  const btnScript = h('button', { text: t.scriptToWindow, onclick: () => { const s = plan.script; close(); onScript(s); } });
  const btnCopy = h('button', { text: t.copyScript, onclick: () => copyText(preview.textContent).catch(() => say(t.noClipboard, 'error')) });
  const btnCancel = h('button', { text: t.cancel, onclick: () => close() });
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide agn-dialog', 'aria-label': W.title },
    h('div', { class: 'dialog-title' }, W.title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, head, pages), status,
    h('div', { class: 'dialog-buttons' }, btnScript, btnCopy, h('span', { class: 'spacer' }), btnBack, btnNext, btnRun, btnCancel));

  function close() { if (busy) return; open = false; asked = -1e9; dlg.close(); dlg.remove(); }
  function say(text, kind = '') { status.className = 'form-status ' + kind; status.textContent = text; }
  const mark = (done) => [...steps.children].forEach((li, i) => { li.className = i < done ? 'done' : i === done ? 'now' : ''; });
  const chosen = () => rows.filter((r) => r.on());
  const picked = () => boxes.filter((b) => b.box.checked).map((b) => b.name);

  function allow() {
    btnBack.hidden = page === 0 || over;
    btnNext.hidden = page === 2;
    btnRun.hidden = page !== 2 || over;
    btnScript.hidden = page !== 2 || over;
    btnCopy.hidden = page !== 2;
    btnNext.disabled = !choices || (page === 0 ? !name.value.trim() || chosen().length < 2 : !picked().length);
    btnRun.disabled = btnScript.disabled = btnCopy.disabled = !plan || busy;
    btnBack.disabled = btnCancel.disabled = busy;
  }

  function show(n) {
    page = n;
    asked++;
    plan = null;
    pages.forEach((p, i) => { p.hidden = i !== n; });
    [...head.children].forEach((li, i) => { li.className = i === n ? 'now' : ''; if (i === n) li.setAttribute('aria-current', 'step'); else li.removeAttribute('aria-current'); });
    if (choices) say('');
    allow();
    if (n === 2) load();
  }
  function next() { if (!btnNext.disabled && page < 2) { show(page + 1); if (page === 1) (boxes.find((b) => !b.box.disabled)?.box || btnBack).focus(); } }

  const build = () => ({ name: name.value.trim(), databases: picked(), replicas: chosen().map((r) => r.get()) });

  function serverRow(s, i, wsfc) {
    const label = (what) => `${what}: ${s.name}`;
    const select = (what, options, value) => {
      const e = h('select', { 'aria-label': label(what) }, options.map(([v, text]) => h('option', { value: v, text })));
      e.value = value;
      return e;
    };
    const use = h('input', { type: 'checkbox', 'aria-label': label(W.use) });
    use.checked = !s.why;
    use.disabled = i === 0 || !!s.why;
    const title = h('td', {}, h('label', { class: 'gs-check' }, use, s.name, i === 0 ? h('span', { class: 'muted', text: ` (${A.roles.primary.toLowerCase()})` }) : null));
    if (s.why) return { on: () => false, tr: h('tr', {}, title, h('td', { colspan: '4', class: 'agn-why', text: s.why })) };
    const mode = select(A.mode, [['sync', A.sync], ['async', A.async]], 'sync');
    const auto = select(A.failover, wsfc ? [['auto', A.automatic], ['manual', A.manual]] : [['manual', A.manual]], wsfc ? 'auto' : 'manual');
    const read = select(A.read, Object.entries(A.reads), 'no');
    const host = h('input', { type: 'text', autocomplete: 'off', spellcheck: 'false', 'aria-label': label(W.host) });
    host.value = s.host;
    const rule = () => {
      if (mode.value === 'async') auto.value = 'manual'; // automatic needs synchronous
      for (const e of [mode, read, host]) e.disabled = !use.checked;
      auto.disabled = !use.checked || !wsfc || mode.value === 'async';
      allow();
    };
    use.addEventListener('change', rule);
    mode.addEventListener('change', rule);
    rule();
    return { on: () => use.checked, tr: h('tr', {}, title, [mode, auto, read].map((e) => h('td', {}, e)), h('td', {}, host, h('span', { class: 'muted', text: ':' + (s.endpoint || '5022') }))),
      get: () => ({ name: s.name, host: host.value.trim(), sync: mode.value === 'sync', automatic: auto.value === 'auto', read: read.value }) };
  }

  function fill() {
    const wsfc = !!choices.cluster;
    cluster.textContent = wsfc ? W.cluster(choices.cluster) : W.noCluster;
    rows = choices.servers.map((s, i) => serverRow(s, i, wsfc));
    servers.replaceChildren(h('table', { class: 'agp-table' }, h('thead', {}, h('tr', {}, [[A.server], [A.mode, A.modeTitle], [A.failover], [A.read, A.readTitle], [W.host, W.hostTitle]].map(([text, tip]) => h('th', { text, title: tip || null })))),
      h('tbody', {}, rows.map((r) => r.tr))));
    boxes = choices.databases.map((d) => {
      const box = h('input', { type: 'checkbox' });
      box.disabled = !!d.why;
      box.addEventListener('change', allow);
      const note = d.why || [W.size(d.sizeMB), d.full && W.full, d.backup && W.backup].filter(Boolean).join(' · ');
      return { name: d.name, box, label: h('label', { class: 'gs-check' }, box, d.name, h('span', { class: 'muted', text: note })) };
    });
    dbs.replaceChildren(...boxes.map((b) => b.label));
    if (!boxes.length) dbs.textContent = W.noDbs;
  }

  async function load() {
    const n = ++asked;
    warn.replaceChildren();
    steps.replaceChildren();
    preview.textContent = '';
    say(W.planning);
    try {
      const x = await call('ag.new-plan', { new: build() });
      if (n !== asked) return;
      plan = x;
      warn.replaceChildren(...x.warnings.map((w) => h('div', { class: 'warn', text: w })));
      steps.replaceChildren(...x.steps.map((s) => h('li', {}, h('strong', { text: s.server }), ` ${s.text}`)));
      preview.textContent = x.script;
      say('');
    } catch (e) { if (n === asked) say(e.message, 'error'); }
    allow();
  }

  async function run() {
    if (busy || over || !plan) return;
    const what = build();
    busy = true;
    allow();
    say(W.running);
    mark(0);
    try {
      const r = await call('ag.create', { new: what, script: plan.script }, mark);
      over = true;
      mark(plan.steps.length);
      r.failed.forEach((i) => { steps.children[i].className = 'failed'; });
      if (r.left.length) {
        preview.textContent = r.left.join('\n\n');
        say(W.left, 'error');
        preview.scrollIntoView({ block: 'nearest' });
      } else say(W.done(what.name), 'ok');
      onDone?.(what.name);
    } catch (e) {
      // The steps before it are done: Back and Next makes the plan again.
      const at = steps.querySelector('.now');
      if (at) at.className = 'failed';
      plan = null;
      say(e.message, 'error');
    }
    busy = false;
    allow();
    if (over) btnCancel.textContent = t.close;
    btnCancel.focus();
  }

  name.addEventListener('input', allow);
  name.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); next(); } });
  onEscape(dlg, close);
  document.body.append(dlg);
  show(0);
  dlg.showModal();
  name.focus();
  say(W.loading);
  call('ag.new', {}).then((x) => {
    if (!open) return;
    choices = x;
    say(x.servers[0].why ? `${x.servers[0].name}: ${x.servers[0].why}` : '', x.servers[0].why ? 'error' : '');
    fill();
    allow();
  }, (e) => { if (open) say(e.message, 'error'); });
}
