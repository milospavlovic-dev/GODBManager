import { h } from '../../core/dom.js';
import { saveText } from '../../core/save.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { onEscape } from '../../ui/escape.js';

// generateDialog scripts a whole database (ADR-0018): options, progress,
// then the script to a file, a query window or the clipboard, with the list
// of what it does not contain. auto ({ drop, to }) is Script Database as:
// everything, without questions, straight to 'window', 'file' or 'clipboard'.
// The dialog then closes by itself unless there is something to read.
export function generateDialog({ db, call, onScript, auto = null }) {
  let running = false;
  const name = h('input', { type: 'text', maxlength: '128', spellcheck: 'false' });
  name.value = db;
  const create = h('input', { type: 'checkbox' });
  const security = h('input', { type: 'checkbox' });
  create.checked = security.checked = true;
  const bar = h('progress', { max: '1', 'aria-label': t.gsReading });
  const status = h('div', { class: 'form-status', role: 'status' });
  const body = h('div', { class: 'dg-dialog-body' },
    h('p', { text: t.gsText }),
    h('label', { class: 'gs-check' }, create, t.gsCreate),
    h('label', { class: 'gs-check' }, security, t.gsSecurity),
    h('label', { class: 'gs-name' }, t.gsName, name),
    h('p', { class: 'gs-hint', text: t.gsNameHint }));
  const btnGo = h('button', { class: 'primary', type: 'submit', text: t.gsGenerate });
  const btnClose = h('button', { type: 'button', text: t.cancel, onclick: () => cancel() });
  const buttons = h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btnGo, btnClose);
  const form = h('form', { onsubmit: (e) => { e.preventDefault(); if (!running) generate(); } }, body, status, buttons);
  const dlg = h('dialog', { class: 'connect-dialog dg-dialog', 'aria-label': t.gsTitle(db) }, h('div', { class: 'dialog-title', text: t.gsTitle(db) }), form);
  onEscape(dlg, cancel);
  document.body.append(dlg);
  dlg.showModal();
  btnGo.focus();
  if (auto) { body.replaceChildren(); btnGo.remove(); generate(); }

  function close() { dlg.close(); dlg.remove(); }

  // The first Cancel stops the work, the next one closes the dialog.
  function cancel() {
    if (running) call('script.cancel', {}).catch(() => {}); else close();
  }

  async function generate() {
    const opts = { name: name.value.trim() || db, create: create.checked, security: security.checked, drop: !!auto?.drop };
    const inputs = [name, create, security, btnGo];
    running = true;
    inputs.forEach((x) => { x.disabled = true; });
    status.className = 'form-status';
    status.textContent = t.gsReading;
    bar.removeAttribute('value');
    body.append(bar);
    try {
      const r = await call('script.database', opts, (n, total) => {
        bar.max = total;
        bar.value = n;
        status.textContent = t.gsProgress(n, total);
      });
      running = false;
      result(opts.name, r);
      if (auto && await deliver(opts.name, r) && !r.missing?.length) close();
    } catch (e) {
      running = false;
      bar.remove();
      if (auto) btnClose.textContent = t.close;
      inputs.forEach((x) => { x.disabled = false; });
      status.className = 'form-status error';
      status.textContent = e.message;
    }
  }

  // deliver sends the script where the menu said; false when the browser
  // refused the clipboard, and then the buttons stay for it.
  async function deliver(target, r) {
    if (auto.to === 'window') onScript(r.text);
    else if (auto.to === 'file') saveText(target + '.sql', r.text);
    else {
      try { await copyText(r.text); } catch { return false; }
    }
    return true;
  }

  function result(target, r) {
    const missing = r.missing || [];
    const kb = new Blob([r.text]).size / 1024;
    body.replaceChildren(
      h('p', { text: t.gsDone(r.objects, kb < 1024 ? `${Math.ceil(kb)} KB` : `${(kb / 1024).toFixed(1)} MB`) }),
      missing.length
        ? h('div', {}, h('p', { class: 'gs-missing', text: t.gsMissing(missing.length) }), h('pre', { class: 'dg-script', tabindex: '0', text: missing.join('\n') }))
        : h('p', { text: t.gsNothingMissing }));
    status.textContent = '';
    const save = h('button', { type: 'button', class: 'primary', text: t.gsSave, onclick: () => saveText(target + '.sql', r.text) });
    buttons.replaceChildren(
      save,
      h('button', { type: 'button', text: t.scriptWindow, onclick: () => { close(); onScript(r.text); } }),
      h('button', { type: 'button', text: t.gsCopy, onclick: async () => {
        try {
          try { await copyText(r.text); } catch { throw new Error(t.noClipboard); }
          status.className = 'form-status ok';
          status.textContent = t.scriptCopied;
        } catch (e) {
          status.className = 'form-status error';
          status.textContent = e.message;
        }
      } }),
      h('span', { class: 'spacer' }),
      btnClose);
    btnClose.textContent = t.close;
    save.focus();
  }
}
