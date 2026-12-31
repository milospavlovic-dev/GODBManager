import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { askDialog } from '../../ui/ask-dialog.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { checkBox } from '../maintenance/dialog.js';
import { onEscape } from '../../ui/escape.js';

// The dialogs of logins and users (ADR-0022). See placeOf for env, call and
// onScript; db is the database of a user; onSaved() is called after a change.

const input = (id, value = '', type = 'text') => {
  const e = h('input', { type, id, maxlength: '128', autocomplete: type === 'password' ? 'new-password' : 'off', spellcheck: 'false' });
  e.value = value;
  return e;
};
const select = (id, options, value) => {
  const e = h('select', { id }, options.map(([v, text]) => h('option', { value: v, text })));
  e.value = value;
  return e;
};
const row = (text, e) => [h('label', { for: e.id, text }), e];

// roleBoxes is a grid of check boxes; on() are the roles that are ticked.
function roleBoxes(all, ticked, { locked = false, onChange = null } = {}) {
  const boxes = all.map((name) => { const c = checkBox(name, name, ticked.includes(name)); c.box.disabled = locked; c.name = name; return c; });
  const e = h('div', { class: 'sec-roles' }, boxes.map((c) => c.label));
  if (onChange) e.addEventListener('change', onChange);
  return { e, on: () => boxes.filter((c) => c.box.checked).map((c) => c.name) };
}

// frame is the window around a form. save() gives the call to make, or
// throws what is wrong; it shows the script and runs it.
function frame({ title, env, call, onScript, onSaved }, body, { what, saveTitle, read }) {
  const status = h('div', { class: 'form-status', role: 'status' });
  const close = () => { for (const p of dlg.querySelectorAll('input[type=password]')) p.value = ''; dlg.close(); dlg.remove(); };
  const btn = h('button', { class: 'primary', text: t.mp.save, onclick: async () => {
    status.textContent = '';
    btn.disabled = true;
    try {
      const data = read();
      const { script } = await call(`${what}.script`, data);
      const how = await scriptDialog({ title: saveTitle(data[what].name), text: [t.sec.saveText, data.password ? t.sec.hidden : ''].join(' ').trim(), script, okText: t.mp.saveNow, env, onScript,
        run: () => call(`${what}.save`, { ...data, script }) });
      if (how) close();
      if (how === 'run') onSaved();
    } catch (e) { status.className = 'form-status error'; status.textContent = e.message; }
    btn.disabled = false;
  } });
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide sec-dialog', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)), h('div', { class: 'dg-dialog-body' }, body), status,
    h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btn, h('button', { text: t.cancel, onclick: () => close() })));
  onEscape(dlg, close);
  document.body.append(dlg);
  dlg.showModal();
  dlg.querySelector('input:not([readonly]):not([disabled])')?.focus();
}

export async function loginDialog(where, id = 0) {
  const S = t.sec, x = await where.call('login.get', { id }), l = x.login;
  const name = input('sec-name', l.name);
  name.readOnly = !!id && l.kind !== 'sql';
  const kind = select('sec-kind', Object.entries(S.kinds).filter(([k]) => (id ? k === l.kind : k === 'sql' || k === 'windows' && x.windows)), l.kind);
  kind.disabled = kind.options.length < 2;
  const password = input('sec-password', '', 'password'), repeat = input('sec-repeat', '', 'password');
  if (id) password.placeholder = S.keep;
  const names = x.databases.map((d) => d.db);
  if (!names.includes(l.defaultDb)) names.push(l.defaultDb);
  const db = select('sec-db', names.map((n) => [n, n]), l.defaultDb);
  const policy = checkBox(...S.policy, l.policy), expires = checkBox(...S.expires, l.expires), change = checkBox(...S.change), enabled = checkBox(...S.enabled, l.enabled), locked = checkBox(...S.locked, l.locked);
  enabled.box.disabled = l.own;
  const closed = h('p', { class: 'op-mail' });
  const everything = h('p', { class: 'op-mail', text: S.everything });
  const server = roleBoxes(x.roles, l.roles, { locked: l.fixed, onChange: () => show() });

  // What it has in each database; a database that is cleared and ticked
  // again gets its roles back.
  const maps = new Map(l.maps.map((m) => [m.db, { ...m, on: true }]));
  const inDb = h('div', { class: 'sec-in' });
  const rows = x.databases.map((d) => {
    const m = maps.get(d.db);
    const box = h('input', { type: 'checkbox', 'aria-label': d.db });
    box.checked = !!m;
    box.disabled = !!m?.owner;
    const text = h('span', { class: 'muted' });
    const e = h('div', { class: 'sec-db', tabindex: '0' }, box, h('span', { text: d.db }), text);
    const r = { d, e, box, text };
    box.addEventListener('change', () => {
      if (!maps.has(d.db)) maps.set(d.db, { db: d.db, user: '', roles: [], owner: false });
      maps.get(d.db).on = box.checked;
      show();
      open(r);
    });
    e.addEventListener('click', (ev) => { if (ev.target !== box) open(r); });
    e.addEventListener('keydown', (ev) => { if (ev.key === 'Enter' && ev.target === e) open(r); });
    return r;
  });
  const label = (r) => {
    const m = maps.get(r.d.db);
    r.text.textContent = !m?.on ? '' : m.owner ? S.owner : [m.user && m.user !== l.name ? m.user : '', m.roles.join(', ')].filter(Boolean).join(': ');
  };
  const open = (r) => {
    for (const o of rows) o.e.classList.toggle('selected', o === r);
    label(r);
    const m = maps.get(r.d.db);
    if (!m?.on || m.owner) { inDb.replaceChildren(h('p', { class: 'muted', text: m?.owner ? S.owner : S.mapsHint })); return; }
    const boxes = roleBoxes(r.d.roles, m.roles, { onChange: () => { m.roles = boxes.on(); label(r); } });
    inDb.replaceChildren(h('b', { text: S.rolesIn(r.d.db) }), boxes.e);
  };
  rows.forEach(label);

  const onlySql = [];
  const show = () => {
    const sql = kind.value === 'sql';
    for (const e of onlySql) e.hidden = !sql;
    name.placeholder = sql ? '' : S.windowsName;
    expires.box.disabled = !policy.box.checked;
    change.box.disabled = !expires.on || !password.value;
    locked.label.hidden = !sql || !l.locked;
    everything.hidden = !server.on().includes('sysadmin');
    // SQL Server refuses a login whose default database it may not use.
    closed.textContent = S.closed(db.value);
    closed.hidden = !everything.hidden || ['master', 'tempdb', 'msdb'].includes(db.value) || !!maps.get(db.value)?.on;
  };
  const pass = [...row(S.password, password), ...row(S.repeat, repeat)];
  onlySql.push(...pass, policy.label, expires.label, change.label);
  const form = h('div', { class: 'op-form' }, row(S.name, name), row(S.kind, kind), pass, policy.label, expires.label, change.label, row(S.defaultDb, db), enabled.label, locked.label, closed);
  form.addEventListener('input', show);
  show();
  open(rows.find((r) => maps.has(r.d.db)) || rows[0]);
  frame({ ...where, title: id ? S.login(l.name) : S.addLogin }, [
    l.own ? h('p', { class: 'muted', text: S.own }) : null, form,
    h('h3', { text: S.roles }), server.e, everything,
    h('h3', { text: S.maps }), h('div', { class: 'sec-maps' }, h('div', { class: 'sec-dbs' }, rows.map((r) => r.e)), inDb)],
  { what: 'login', saveTitle: S.saveLogin, read: () => {
    const sql = kind.value === 'sql';
    if (sql && password.value !== repeat.value) throw new Error(S.differ);
    return { password: sql ? password.value : '', login: { ...l, name: name.value.trim(), kind: kind.value, enabled: enabled.box.checked, defaultDb: db.value,
      policy: sql && policy.on, expires: sql && expires.on, change: sql && change.on, locked: locked.on, roles: server.on(),
      maps: [...maps.values()].filter((m) => m.on).map(({ on, ...m }) => m) } };
  } });
}

export async function userDialog(where, id = 0) {
  const S = t.sec, { db, call } = where, x = await call('user.get', { db, id }), u = x.user;
  const name = input('sec-name', u.name);
  const logins = x.logins.map((n) => [n, n]);
  if (!id) logins.push(['', S.noLogin]);
  else if (u.orphan) logins.unshift(['', S.choose]);
  else { logins.length = 0; logins.push([u.login, u.login || S.noLogin]); }
  // The login of the same name is most often the one.
  const same = x.logins.find((n) => n.toLowerCase() === u.name.toLowerCase());
  const login = select('sec-login', logins, id ? (u.orphan && same) || u.login : logins[0][0]);
  login.disabled = !!id && !u.orphan;
  const schemas = x.schemas.map((n) => [n, n]);
  if (!x.schemas.includes(u.schema)) schemas.push([u.schema, u.schema]);
  const schema = select('sec-schema', schemas, u.schema);
  const roles = roleBoxes(x.roles, u.roles);
  if (!id) {
    // The user is named as its login until another name is typed.
    let typed = false;
    const follow = () => { if (!typed) name.value = login.value; };
    name.addEventListener('input', () => { typed = !!name.value; });
    login.addEventListener('change', follow);
    follow();
  }
  frame({ ...where, title: id ? S.user(u.name, db) : S.addUser(db) }, [
    u.orphan ? h('p', { class: 'op-mail', text: S.orphan }) : null,
    h('div', { class: 'op-form' }, row(S.userLogin, login), row(S.name, name), row(S.schema, schema)),
    h('h3', { text: S.dbRoles }), roles.e],
  { what: 'user', saveTitle: S.saveUser, read: () => ({ db, user: { ...u, name: name.value.trim(), login: login.value, schema: schema.value, roles: roles.on() } }) });
}

// dropDialog deletes a login or a user, after its name is typed for a login.
export async function dropDialog({ env, call, onScript, onSaved, kind, name, db, server }, id) {
  const S = t.sec, login = kind === 'login';
  const users = checkBox(...S.dropUsers, false);
  const title = login ? S.dropLogin(name) : S.dropUser(name);
  const text = login ? S.dropLoginText(name, server) : S.dropUserText(name, db);
  // Whether it can be deleted is known before anything is asked.
  let plan = await call(`${kind}.drop-plan`, { db, id, users: false });
  if (login && plan.notes.length) {
    if (!await askDialog({ title, env, text: [text, ...plan.notes].join('\n'), body: users.label, buttons: [['next', S.next, 'primary']] })) return;
    plan = await call('login.drop-plan', { id, users: users.on });
  }
  const how = await scriptDialog({ title, text: [text, ...plan.notes].join('\n'), script: plan.script, okText: t.delete, danger: true, env, onScript, type: login ? name : '',
    run: () => call(`${kind}.drop`, { db, id, title: name, users: users.on, script: plan.script }) });
  if (how === 'run') onSaved();
}
