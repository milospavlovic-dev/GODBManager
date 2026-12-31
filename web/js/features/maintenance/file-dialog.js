import { h } from '../../core/dom.js';
import { envBadge } from '../../core/env.js';
import { t } from '../../i18n/en.js';
import { shown, sizeText } from './file-model.js';
import { onEscape } from '../../ui/escape.js';

// fileDialog chooses backup files on the machine of the server. paths are
// those chosen before: it opens in the folder of the first one, and they
// are marked where they are found. Resolves with the paths, or null.
export function fileDialog({ env, call, paths = [] }) {
  const F = t.fd;
  return new Promise((resolve) => {
    let folder = null, asked = 0;
    const before = new Set(paths), chosen = new Set();
    const drives = h('select', { id: 'fd-drive', 'aria-label': F.drive, onchange: () => open(drives.value) });
    const path = h('input', { type: 'text', id: 'fd-path', 'aria-label': F.folder, spellcheck: 'false', autocomplete: 'off' });
    const btnUp = h('button', { type: 'button', text: F.up, title: F.upTitle, onclick: () => open(folder.parent) });
    const btnGo = h('button', { type: 'button', text: F.go, onclick: () => open(path.value) });
    const kind = h('select', { id: 'fd-kind', 'aria-label': F.show, onchange: () => draw() }, h('option', { value: '', text: F.backups }), h('option', { value: 'all', text: F.all }));
    const rows = h('tbody');
    const list = h('div', { class: 'am-table fd-list' }, h('table', { class: 'stat-table' },
      h('thead', {}, h('tr', {}, h('th', { text: F.name }), h('th', { text: F.time }), h('th', { text: F.size }))), rows));
    const note = h('div', { class: 'muted fd-note' });
    const status = h('div', { class: 'form-status', role: 'status' });
    const btnOk = h('button', { type: 'button', class: 'primary', text: t.ok, disabled: true, onclick: () => done([...chosen]) });
    const dlg = h('dialog', { class: 'connect-dialog dg-dialog mt-dialog wide fd-dialog', 'aria-label': F.title },
      h('div', { class: 'dialog-title' }, F.title, envBadge(env)),
      h('div', { class: 'dg-dialog-body' }, h('div', { class: 'fd-bar' }, drives, btnUp, path, btnGo), list, h('div', { class: 'fd-bar' }, kind, note)), status,
      h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }), btnOk, h('button', { type: 'button', text: t.cancel, onclick: () => done(null) })));

    function done(v) { asked = -1e9; dlg.close(); dlg.remove(); resolve(v); }
    function say(text, error = false) { status.className = 'form-status' + (error ? ' error' : ''); status.textContent = text; }
    // Files chosen in other folders stay chosen, so how many there are is always in view.
    const count = () => { btnOk.disabled = !chosen.size; say(chosen.size ? F.chosen(chosen.size) : ''); };

    function row(e) {
      const cells = [h('td', { text: e.time || '' }), h('td', { class: 'num', text: e.folder ? '' : sizeText(e.size) })];
      if (e.folder) return h('tr', {}, h('td', {}, h('button', { type: 'button', class: 'fd-folder', text: '📁 ' + e.name, onclick: () => open(e.path) })), cells);
      const box = h('input', { type: 'checkbox' });
      box.checked = chosen.has(e.path);
      const tr = h('tr', { 'aria-selected': String(box.checked) }, h('td', {}, h('label', {}, box, e.name)), cells);
      const mark = () => { chosen[box.checked ? 'add' : 'delete'](e.path); tr.setAttribute('aria-selected', String(box.checked)); count(); };
      box.addEventListener('change', mark);
      tr.addEventListener('click', (ev) => { if (!ev.target.closest('label')) { box.checked = !box.checked; mark(); } });
      tr.addEventListener('dblclick', () => { chosen.add(e.path); done([...chosen]); });
      return tr;
    }

    function draw() {
      const some = shown(folder.entries, kind.value === 'all'), hidden = folder.entries.length - some.length;
      rows.replaceChildren(...some.map(row));
      note.textContent = [!folder.entries.length && F.empty, hidden && F.hidden(hidden), folder.cut && F.cut].filter(Boolean).join(' ');
    }

    async function open(where, start = false) {
      const n = ++asked;
      say(F.reading);
      try {
        const x = await call('restore.folder', { path: where, start });
        if (n !== asked) return;
        folder = x;
      } catch (e) {
        if (n !== asked) return;
        if (folder) drives.value = driveOf(folder);
        say(e.message, true);
        return;
      }
      path.value = folder.path;
      btnUp.disabled = !folder.parent;
      drives.replaceChildren(...folder.drives.map((d) => h('option', { value: d, text: d })));
      drives.value = driveOf(folder); // nothing for \\server\share
      drives.hidden = folder.drives.length < 2;
      for (const e of folder.entries) if (before.delete(e.path)) chosen.add(e.path);
      draw();
      count();
      list.scrollTop = 0;
    }
    const driveOf = (f) => f.drives.find((d) => f.path.toLowerCase().startsWith(d.toLowerCase())) ?? '';

    path.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); open(path.value); } });
    onEscape(dlg, () => { done(null); });
    btnUp.disabled = true;
    drives.hidden = true;
    document.body.append(dlg);
    dlg.showModal();
    path.focus();
    open(paths[0] ?? '', true);
  });
}
