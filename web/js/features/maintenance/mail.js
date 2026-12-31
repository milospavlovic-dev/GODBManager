import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { t } from '../../i18n/en.js';
import { checkBox } from './dialog.js';
import { sure } from '../../ui/sure.js';
import { onEscape } from '../../ui/escape.js';

const again = 1000, longest = 90; // ms between looks at a test mail, and how many

// mailDialog sets up Database Mail: a profile with its mail server, a test
// mail, and what became of the last mails. The password typed in goes to the
// server once and is not kept here. See taskDialog for env, call, onScript.
export async function mailDialog({ env, call, onScript, server }) {
  const O = t.mail;
  let state = await call('mail.get', {}), id = state.profiles[0]?.id || 0, closed = false, saved = '';
  const text = (key, max, type = 'text') => h('input', { type, id: `ml-${key}`, maxlength: String(max), autocomplete: type === 'password' ? 'new-password' : 'off', spellcheck: 'false' });
  const f = { name: text('name', 128), email: text('email', 128), display: text('display', 128), server: text('server', 128), port: text('port', 5), user: text('user', 128), password: text('password', 128, 'password') };
  const auth = h('select', { id: 'ml-auth' }, ['password', 'none', 'service'].map((v) => h('option', { value: v, text: O.auths[v] })));
  const pick = h('select', { id: 'ml-pick' });
  const tls = checkBox(...O.tls), agent = checkBox(...O.agent);
  const to = h('input', { type: 'text', id: 'ml-to', maxlength: '256', autocomplete: 'off', spellcheck: 'false' });
  const status = h('div', { class: 'form-status', role: 'status' });
  const off = h('p', { class: 'op-mail' }), more = h('p', { class: 'muted' }), plain = h('p', { class: 'op-mail', text: O.plain }), linux = h('div', { class: 'ml-linux' });
  const mails = h('div', { class: 'ml-mails' });
  const current = () => state.profiles.find((p) => p.id === id);
  const say = (s, kind = '') => { status.className = `form-status ${kind}`; status.textContent = s; };
  const close = () => { closed = true; f.password.value = ''; dlg.close(); dlg.remove(); };

  const read = () => ({
    id, name: f.name.value.trim(), email: f.email.value.trim(), display: f.display.value.trim(), server: f.server.value.trim(),
    port: /^\d+$/.test(f.port.value.trim()) ? +f.port.value.trim() : 0, tls: tls.on, auth: auth.value, user: auth.value === 'password' ? f.user.value.trim() : '', agent: agent.box.checked, // also when it cannot be cleared
  });
  const changed = () => JSON.stringify(read()) !== saved || !!f.password.value;
  const show = () => {
    const p = read(), old = current();
    for (const e of dlg.querySelectorAll('.ml-login')) e.hidden = p.auth !== 'password';
    f.password.placeholder = old?.auth === 'password' && old.user === p.user && old.server.toLowerCase() === p.server.toLowerCase() ? O.kept : '';
    plain.hidden = p.tls || p.auth === 'none';
    btnSave.disabled = !changed();
    btnDelete.hidden = !id;
    btnTest.disabled = !id || !state.enabled || changed();
    btnTest.title = btnTest.disabled ? O.saveFirst : '';
    linux.hidden = state.agentSet || !old;
    if (old) linux.replaceChildren(h('p', { class: 'muted', text: O.linux }), h('pre', { class: 'dg-script', text: O.linuxCommand(old.name) }));
  };
  const showMails = () => {
    mails.replaceChildren(...state.mails.length ? state.mails.map((m) => h('div', { class: `ml-mail ${m.state}` },
      h('span', { text: m.time }), h('b', { text: O.states[m.state] || m.state }), h('span', { text: m.to }), h('span', { text: m.subject }),
      m.error ? h('div', { class: 'ml-why', text: m.error }) : null)) : [h('p', { class: 'muted', text: O.noMails })]);
  };
  const fill = () => {
    const p = current() || { name: '', email: '', display: '', server: '', port: 587, tls: true, auth: 'password', user: '', agent: state.agentSet && !state.profiles.some((x) => x.agent) };
    pick.replaceChildren(...state.profiles.map((x) => h('option', { value: String(x.id), text: x.agent ? O.forAgent(x.name) : x.name })), h('option', { value: '0', text: O.add }));
    pick.value = String(id);
    for (const k of ['name', 'email', 'display', 'server', 'user']) f[k].value = p[k];
    f.port.value = String(p.port);
    f.password.value = '';
    tls.box.checked = p.tls;
    auth.value = p.auth;
    agent.box.checked = p.agent;
    agent.box.disabled = !!p.agent && !!id; // another profile takes it over
    agent.label.hidden = !state.agentSet;
    off.hidden = state.enabled;
    off.textContent = O.off;
    more.hidden = !(p.accounts > 1);
    more.textContent = O.more(p.accounts);
    saved = id ? JSON.stringify(read()) : '';
    show();
  };
  const load = async () => { state = await call('mail.get', {}); showMails(); };

  const btnSave = h('button', { class: 'primary', text: t.mp.save, onclick: async () => {
    const profile = read(), password = profile.auth === 'password' ? f.password.value : '';
    say('');
    try {
      const { script } = await call('mail.script', { profile, password });
      const how = await scriptDialog({ title: O.saveTitle(profile.name), text: O.saveText, script, okText: t.mp.saveNow, env, onScript, run: () => call('mail.save', { profile, password, script }) });
      if (how === 'script') { close(); return; }
      if (!how) return;
      await load();
      id = state.profiles.find((p) => p.name === profile.name)?.id || 0;
      fill();
      say(O.saved, 'ok');
    } catch (e) { say(e.message, 'error'); }
  } });
  const btnDelete = h('button', { text: t.delete, onclick: async () => {
    const p = current();
    if (!p || !await sure('delete', O.confirmDelete(p.name, server, p.agent), env)) return;
    try {
      await call('mail.delete', { id, title: p.name });
      await load();
      id = state.profiles[0]?.id || 0;
      fill();
      say('');
    } catch (e) { say(e.message, 'error'); }
  } });
  const btnTest = h('button', { text: O.test, onclick: async () => {
    btnTest.disabled = true;
    say(O.sending);
    try {
      const { id: mail } = await call('mail.test', { id, title: current().name, to: to.value.trim() });
      for (let n = 0; n < longest && !closed; n++) {
        await new Promise((r) => { setTimeout(r, again); });
        if (closed) return;
        await load();
        const m = state.mails.find((x) => x.id === mail);
        if (m?.state === 'sent') { say(O.sent(m.to), 'ok'); break; }
        if (m?.state === 'failed' || m?.error) { say(O.failed(m.error), 'error'); break; }
        if (n === longest - 1) say(O.waiting);
      }
    } catch (e) { say(e.message, 'error'); }
    show();
  } });
  const row = (key, e, cls = '') => [h('label', { for: e.id, text: O[key], class: cls }), cls ? (e.classList.add(cls), e) : e];
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide ml-dialog', 'aria-label': O.title },
    h('div', { class: 'dialog-title' }, O.title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, off,
      h('div', { class: 'op-form' }, row('profile', pick), row('name', f.name), row('email', f.email), row('display', f.display), row('server', f.server), row('port', f.port), tls.label,
        row('auth', auth), row('user', f.user, 'ml-login'), row('password', f.password, 'ml-login'), agent.label),
      plain, more, linux,
      h('h3', { text: O.testTitle }), h('div', { class: 'ml-test' }, to, btnTest),
      h('h3', { text: O.mails }), mails), status,
    h('div', { class: 'dialog-buttons' }, btnDelete, h('span', { class: 'spacer' }), btnSave, h('button', { text: t.close, onclick: () => close() })));
  to.placeholder = O.to;
  to.setAttribute('aria-label', O.to);
  onEscape(dlg, close);
  dlg.querySelector('.op-form').addEventListener('input', (e) => { if (e.target !== pick) show(); });
  pick.addEventListener('change', () => { id = +pick.value; say(''); fill(); });
  document.body.append(dlg);
  fill();
  showMails();
  dlg.showModal();
  (id ? to : f.name).focus();
}
