import { h } from '../../core/dom.js';
import { api } from '../../core/api.js';
import { t } from '../../i18n/en.js';
import { ENVS, setEnv } from '../../core/env.js';
import { sure } from '../../ui/sure.js';
import { onEscape } from '../../ui/escape.js';

// "Connect to Server", with the fields of the SSMS dialog (ADR-0013).
// Resolves with {profile, password} (password only when it is not saved)
// or null when cancelled. Connect saves the connection, like the SSMS MRU.
// required: the dialog is the way into the application (network mode), so it
// cannot be cancelled; the result then also has the new state.
export function connectDialog({ selectId = null, askPasswordFor = null, error = null, required = false } = {}) {
  return new Promise(async (resolve) => {
    let profiles = [];
    try { profiles = await api('GET', '/api/profiles'); } catch { /* shown on save */ }

    const input = (id, props = {}) => h('input', { id, autocomplete: 'off', spellcheck: 'false', ...props });
    const f = {
      name: input('cd-name', { placeholder: t.optional }),
      server: input('cd-server', { placeholder: 'host, host,port or host\\instance', 'aria-required': 'true' }),
      auth: h('select', { id: 'cd-auth' }, h('option', { value: 'sql', text: t.sqlAuth }),
        h('option', { value: 'windows', text: t.windowsAuth })),
      login: input('cd-login'),
      // Not new-password: that makes browsers offer to generate one. This is
      // the existing password of the SQL Server login.
      password: input('cd-password', { type: 'password', 'data-lpignore': 'true', 'data-1p-ignore': 'true' }),
      remember: h('input', { id: 'cd-remember', type: 'checkbox' }),
      database: input('cd-database', { placeholder: '<default>' }),
      encrypt: h('select', { id: 'cd-encrypt' },
        h('option', { value: 'mandatory', text: 'Mandatory' }),
        h('option', { value: 'optional', text: 'Optional' }),
        h('option', { value: 'strict', text: 'Strict (SQL Server 2022 and Azure SQL)' })),
      trust: h('input', { id: 'cd-trust', type: 'checkbox' }),
      hostInCert: input('cd-hostcert'),
      timeout: input('cd-timeout', { type: 'number', min: '1', max: '600', value: '30' }),
      env: h('select', { id: 'cd-env' }, h('option', { value: '', text: t.envNone }), ENVS.map((e) => h('option', { value: e, text: t.envNames[e] }))),
      appName: input('cd-appname', { placeholder: 'GODBManager' }),
    };
    let current = null; // selected saved profile
    let passwordTouched = false;
    f.password.addEventListener('input', () => { passwordTouched = true; });

    const row = (label, el, hint) => h('label', { class: 'field', for: el.id }, h('span', { text: label }), el, hint ? h('small', { text: hint }) : null);
    const check = (label, el) => h('label', { class: 'check', for: el.id }, el, h('span', { text: label }));

    const list = h('ul', { class: 'profile-list', role: 'listbox', 'aria-label': t.savedConnections });
    const status = h('div', { class: 'form-status', role: 'status' });
    const btnDelete = h('button', { type: 'button', text: t.delete });
    const btnTest = h('button', { type: 'button', text: t.testConnection });
    const btnCancel = h('button', { type: 'button', text: t.cancel, hidden: required });
    const btnConnect = h('button', { type: 'submit', class: 'primary', text: t.connect });

    const form = h('form', { class: 'connect-form', method: 'dialog', novalidate: true },
      h('div', { class: 'connect-body' },
        h('div', { class: 'connect-side' }, h('div', { class: 'side-title', text: t.savedConnections }), list,
          h('button', { type: 'button', class: 'link', text: '+ ' + t.newConnection, onclick: () => select(null) })),
        h('div', { class: 'connect-main' },
          h('fieldset', {}, h('legend', { text: t.login }),
            row(t.serverType, h('select', { id: 'cd-type', disabled: true }, h('option', { text: 'Database Engine' }))),
            row(t.serverName, f.server),
            row(t.authentication, f.auth),
            row(t.loginName, f.login),
            row(t.password, f.password),
            check(t.rememberPassword, f.remember),
            row(t.environment, f.env, t.envHint)),
          h('fieldset', {}, h('legend', { text: t.connectionProperties }),
            row(t.databaseName, f.database),
            row(t.encrypt, f.encrypt),
            check(t.trustServerCertificate, f.trust),
            row(t.hostNameInCertificate, f.hostInCert),
            row(t.connectionTimeout, f.timeout, t.seconds),
            row(t.applicationName, f.appName),
            row(t.connectionName, f.name)))),
      status,
      h('div', { class: 'dialog-buttons' }, btnDelete, h('span', { class: 'spacer' }), btnTest, btnConnect, btnCancel));

    const dlg = h('dialog', { class: 'connect-dialog', 'aria-label': t.connectToServer },
      h('div', { class: 'dialog-title' }, h('img', { src: 'icon.svg', alt: '', width: 20, height: 20 }), t.connectToServer), form);
    document.body.append(dlg);

    // Windows logins are user@domain (Kerberos) or DOMAIN\user (NTLM).
    function authChanged() { f.login.placeholder = f.auth.value === 'windows' ? 'user@domain.name' : ''; }
    f.auth.addEventListener('change', authChanged);

    function renderList() {
      list.replaceChildren(...profiles.map((p) => h('li', {
        role: 'option', 'aria-selected': String(current && current.id === p.id), tabindex: '0',
        title: `${p.server} · ${p.login}`, onclick: () => select(p), onkeydown: (e) => { if (e.key === 'Enter') select(p); },
      }, h('span', { class: 'pname' }, p.environment ? h('span', { class: `env-dot env-${p.environment}`, title: t.envNames[p.environment] }) : null, p.name), h('small', { text: p.name.includes(p.server) ? p.login : p.server }))));
    }

    function select(p) {
      current = p;
      passwordTouched = false;
      f.name.value = p ? p.name : '';
      f.server.value = p ? p.server : '';
      f.auth.value = p ? p.auth : 'sql';
      authChanged();
      f.login.value = p ? p.login : '';
      f.password.value = '';
      f.password.placeholder = p && p.hasPassword ? t.passwordSaved : '';
      f.remember.checked = p ? p.rememberPassword : false;
      f.database.value = p ? (p.database || '') : '';
      f.encrypt.value = p ? p.encrypt : 'mandatory';
      f.trust.checked = p ? p.trustServerCertificate : false;
      f.hostInCert.value = p ? (p.hostNameInCertificate || '') : '';
      f.timeout.value = String(p ? p.connectTimeout : 30);
      f.env.value = p ? (p.environment || '') : '';
      f.appName.value = p ? (p.appName || '') : '';
      btnDelete.disabled = !p;
      status.textContent = '';
      status.className = 'form-status';
      renderList();
    }

    function values() {
      const v = {
        name: f.name.value, server: f.server.value, auth: f.auth.value, login: f.login.value,
        rememberPassword: f.remember.checked, database: f.database.value, encrypt: f.encrypt.value,
        trustServerCertificate: f.trust.checked, hostNameInCertificate: f.hostInCert.value,
        connectTimeout: parseInt(f.timeout.value, 10) || 30, appName: f.appName.value, environment: f.env.value,
      };
      // null keeps the saved password; a typed one replaces it.
      v.password = passwordTouched || !(current && current.hasPassword) ? f.password.value : null;
      return v;
    }

    function setStatus(text, kind) { status.textContent = text; status.className = 'form-status ' + (kind || ''); }

    function close(result) { dlg.remove(); resolve(result); }

    btnCancel.addEventListener('click', () => close(null));
    onEscape(dlg, () => { if (!required) close(null); });

    btnTest.addEventListener('click', async () => {
      setStatus(t.testing);
      btnTest.disabled = true;
      try {
        const v = values();
        if (current) v.profileId = current.id;
        const r = await api('POST', '/api/connection-test', v);
        if (r.ok) setStatus(t.testOk(r.server), 'ok');
        else setStatus(r.error, 'error');
      } catch (ex) { setStatus(ex.message, 'error'); }
      btnTest.disabled = false;
    });

    btnDelete.addEventListener('click', async () => {
      if (!current || !await sure('delete', t.confirmDelete(current.name))) return;
      try {
        await api('DELETE', '/api/profiles/' + encodeURIComponent(current.id));
        profiles = profiles.filter((p) => p.id !== current.id);
        select(profiles[0] || null);
      } catch (ex) { setStatus(ex.message, 'error'); }
    });

    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      if (!f.server.value.trim()) { setStatus(t.needServer, 'error'); f.server.focus(); return; }
      btnConnect.disabled = true;
      try {
        const v = values();
        // Like SSMS: connect first; on failure stay in the dialog and save nothing.
        setStatus(t.connecting);
        if (current) v.profileId = current.id;
        const r = await api('POST', '/api/connect', v);
        if (!r.ok) {
          setStatus(r.error, 'error');
          btnConnect.disabled = false;
          return;
        }
        // A password that is not remembered is passed once to open the tab.
        const password = !r.profile.rememberPassword && v.password !== null ? v.password : null;
        setEnv(r.profile.id, r.profile.environment);
        close({ profile: r.profile, password, state: r.state });
      } catch (ex) {
        setStatus(ex.message, 'error');
        btnConnect.disabled = false;
      }
    });

    const initial = profiles.find((p) => p.id === (askPasswordFor || selectId)) || profiles[0] || null;
    select(initial);
    dlg.showModal();
    if (error) {
      setStatus(error, 'error');
      btnConnect.focus();
    } else if (askPasswordFor && initial) {
      setStatus(t.enterPassword, 'error');
      f.password.focus();
    } else if (!initial) {
      f.server.focus();
    } else {
      btnConnect.focus();
    }
  });
}
