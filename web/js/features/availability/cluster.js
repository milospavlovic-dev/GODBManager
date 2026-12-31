import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

const remembered = () => { try { return localStorage.getItem('godbm.ssh-user') || ''; } catch { return ''; } };

// clusterDialog gives GODBManager the access to a Pacemaker cluster that a
// failover with one click needs (ADR-0025): a script to run once on each
// server, and the SSH key of each one for the user to compare.
export function clusterDialog({ group, env, call, onDone }) {
  const C = t.clu;
  let nodes = [], busy = false, saved = false, turn = 0;
  const pre = h('pre', { class: 'dg-script mt-script', tabindex: '0', 'aria-label': t.mt.script });
  const list = h('tbody');
  const status = h('div', { class: 'form-status', role: 'status' });
  const btnCopy = h('button', { text: t.copyScript, disabled: true, onclick: () => copyText(pre.textContent).then(() => say(C.copied, 'ok'), () => say(t.noClipboard, 'error')) });
  const user = h('input', { type: 'text', spellcheck: 'false', autocomplete: 'off', placeholder: C.userHint, 'aria-label': C.user, value: remembered() });
  const btnTerm = h('button', { class: 'primary', text: C.terminal, disabled: true, onclick: terminal });
  const btnCheck = h('button', { text: C.check, disabled: true, onclick: () => check() });
  const btnSave = h('button', { class: 'primary', text: C.save, disabled: true, onclick: () => save(nodes) });
  const btnRemove = h('button', { text: C.remove, hidden: true, onclick: () => save([]) });
  const btnClose = h('button', { text: t.close, onclick: close });
  const title = C.title(group);
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide', 'aria-label': title },
    h('div', { class: 'dialog-title' }, title, envBadge(env)),
    h('div', { class: 'dg-dialog-body' }, h('p', { text: C.text }), h('h3', { text: C.one }), h('p', { text: C.oneText }), h('div', { class: 'clu-term' }, h('label', {}, C.user, user), btnTerm), h('details', {}, h('summary', { text: C.byHand }), h('p', { text: C.byHandText }), pre, btnCopy),
      h('h3', { text: C.two }), h('p', { text: C.twoText }),
      h('table', { class: 'clu-nodes' }, h('thead', {}, h('tr', {}, h('th', { text: C.server }), h('th', { text: C.address }), h('th', { text: C.key }))), list)), status,
    h('div', { class: 'dialog-buttons' }, btnRemove, h('span', { class: 'spacer' }), btnCheck, btnSave, btnClose));

  function close() { if (busy) return; dlg.close(); dlg.remove(); }
  function say(text, kind = '') { status.className = 'form-status ' + kind; status.textContent = text; }

  function draw() {
    list.replaceChildren(...nodes.map((n) => {
      const address = h('input', { type: 'text', value: n.address, spellcheck: 'false', autocomplete: 'off', 'aria-label': `${C.address}: ${n.server}` });
      // Another address may be another server: its key is asked again.
      address.addEventListener('input', () => { Object.assign(n, { address: address.value.trim(), hostKey: '', fingerprint: '', error: '', ok: false }); result.textContent = ''; btnSave.disabled = true; });
      const result = h('td', { class: n.error ? 'clu-bad' : n.ok ? 'clu-ok' : null, text: n.error ? `✖ ${n.error}` : n.ok ? `✔ ${n.fingerprint}` : n.hostKey ? C.accepted : '' });
      if (n.error && n.fingerprint) result.append(h('div', { class: 'clu-fp', text: n.fingerprint }));
      return h('tr', {}, h('td', { text: n.server }), h('td', {}, address), result);
    }));
  }

  // The terminal asks for the passwords, GODBManager never sees them.
  async function terminal() {
    let open = false;
    await work(C.opening, async () => {
      const rest = nodes.filter((n) => !n.ok);
      try { localStorage.setItem('godbm.ssh-user', user.value.trim()); } catch { /* only a convenience */ }
      await call('ag.cluster-terminal', { group, user: user.value.trim(), nodes: send(rest.length ? rest : nodes) });
      say(C.opened, 'ok');
      open = true;
    });
    if (!open) return;
    // When it is done with the servers, they are checked without a click.
    const mine = ++turn;
    while (dlg.open && mine === turn) {
      await new Promise((r) => setTimeout(r, 1500));
      if (!dlg.open || mine !== turn || busy) continue;
      try { if (await call('ag.cluster-waiting', { group })) continue; } catch { return; }
      if (!dlg.open || mine !== turn || busy) continue;
      turn++;
      check();
    }
  }

  async function work(text, run) {
    if (busy) return;
    busy = true;
    btnTerm.disabled = btnCheck.disabled = btnSave.disabled = btnRemove.disabled = btnClose.disabled = true;
    say(text);
    try { await run(); } catch (e) { say(e.message, 'error'); }
    busy = false;
    btnTerm.disabled = btnCheck.disabled = btnRemove.disabled = btnClose.disabled = false;
    btnSave.disabled = !nodes.length || !nodes.every((n) => n.ok);
  }

  const send = (all) => all.map(({ server, address, hostKey }) => ({ server, address, hostKey }));
  const check = () => work(C.checking, async () => {
    const r = await call('ag.cluster-check', { group, nodes: send(nodes) });
    nodes = r.map((x) => ({ ...x, ok: !x.error }));
    // A key that was not accepted yet is kept only when all went well.
    for (const n of nodes) if (n.error && !n.known) n.hostKey = '';
    draw();
    list.parentElement.scrollIntoView({ block: 'nearest' });
    say(nodes.every((n) => n.ok) ? C.compare : C.some, nodes.every((n) => n.ok) ? 'ok' : 'error');
  });
  const save = (all) => work(C.saving, async () => {
    await call('ag.cluster-save', { group, nodes: send(all) });
    saved = all.length > 0;
    btnRemove.hidden = !saved;
    say(saved ? C.saved : C.removed, 'ok');
    onDone?.();
  });

  onEscape(dlg, close);
  document.body.append(dlg);
  dlg.showModal();
  btnClose.focus();
  work(C.loading, async () => {
    const r = await call('ag.cluster', { group });
    pre.textContent = r.script;
    nodes = r.nodes.map((n) => ({ ...n, ok: false }));
    saved = nodes.some((n) => n.hostKey);
    btnRemove.hidden = !saved;
    btnCopy.disabled = false;
    draw();
    say('');
  });
}
