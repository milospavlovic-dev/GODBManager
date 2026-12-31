import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

// listenerDialog adds a listener to a group (ADR-0028). call goes to the
// primary. With several networks the listener takes an address in each.
export function listenerDialog({ group, env, call, onScript, onDone }) {
  const L = t.agl, title = L.title(group);
  let open = true, mask = '255.255.255.0';
  const input = (id, value = '') => { const e = h('input', { type: 'text', id, autocomplete: 'off', spellcheck: 'false' }); e.value = value; return e; };
  const name = input('agl-name'), port = input('agl-port', '1433');
  const rows = h('div', { class: 'agl-ips' }), hint = h('p', { class: 'muted' });
  const status = h('div', { class: 'form-status', role: 'status' });
  const say = (text, kind = '') => { status.className = 'form-status ' + kind; status.textContent = text; };
  const addRow = () => {
    const ip = input(null), m = input(null, mask);
    ip.setAttribute('aria-label', L.ip);
    m.setAttribute('aria-label', L.mask);
    const row = h('div', { class: 'agl-ip' }, ip, m, rows.children.length ? h('button', { text: '×', 'aria-label': L.remove, title: L.remove, onclick: () => row.remove() }) : null);
    row.get = () => ({ ip: ip.value.trim(), mask: ip.value.includes(':') ? '' : m.value.trim() });
    row.mask = m;
    rows.append(row);
    return ip;
  };
  addRow();
  const build = () => {
    if (!/^\d{1,5}$/.test(port.value.trim())) throw new Error(L.badPort);
    return { group, name: name.value.trim(), port: +port.value, addresses: [...rows.children].map((r) => r.get()) };
  };
  const btn = h('button', { class: 'primary', text: t.agn.next, disabled: true, onclick: async () => {
    say(t.agn.planning);
    btn.disabled = true;
    try {
      const listener = build(), { script, warnings } = await call('ag.listener-script', { listener });
      say('');
      const how = await scriptDialog({ title, text: [...warnings.map((w) => `⚠ ${w}`), L.runs].join('\n\n'), script, okText: L.run, env, onScript, run: () => call('ag.listener-add', { listener, script }) });
      if (how) close();
      if (how === 'run') onDone();
    } catch (e) { say(e.message, 'error'); }
    btn.disabled = false;
  } });
  const close = () => { open = false; dlg.close(); dlg.remove(); };
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog agl-dialog', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: L.text }),
      h('div', { class: 'agl-form' }, h('label', { for: 'agl-name', text: L.name }), name, h('label', { for: 'agl-port', text: L.port }), port, h('span', { text: L.address }), rows),
      h('button', { text: L.more, title: L.moreTitle, onclick: () => addRow().focus() }), hint), status,
    h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btn, h('button', { text: t.cancel, onclick: close })));
  onEscape(dlg, close);
  dlg.addEventListener('keydown', (e) => { if (e.key === 'Enter' && e.target.matches('input') && !btn.disabled) { e.preventDefault(); btn.click(); } });
  document.body.append(dlg);
  dlg.showModal();
  name.focus();
  say(t.agn.loading);
  call('ag.listener', { group }).then((x) => {
    if (!open) return;
    if (x.exists) { say(L.exists(x.exists), 'error'); return; }
    say('');
    btn.disabled = false;
    if (x.networks.length) {
      const old = mask;
      mask = x.networks[0].mask || mask;
      for (const r of rows.children) if (r.mask.value === old) r.mask.value = mask;
      hint.textContent = L.networks(x.networks.map((n) => `${n.ip} / ${n.mask}`).join(', '));
    }
  }, (e) => { if (open) say(e.message, 'error'); });
}
