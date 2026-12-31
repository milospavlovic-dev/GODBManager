import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { checkBox, taskDialog } from './dialog.js';

// backupDialog is Back Up. See taskDialog for where.
export function backupDialog(where) {
  const M = t.mt, B = M.backup;
  let states = new Map();
  const select = (id, options) => h('select', { id }, Object.entries(options).map(([value, text]) => h('option', { value, text })));
  const type = select('mt-type', B.types);
  const compression = select('mt-compression', B.compressions);
  const certificate = h('select', { id: 'mt-cert' }, h('option', { value: '', text: B.noEncryption }));
  const folder = h('input', { type: 'text', id: 'mt-folder', spellcheck: 'false', autocomplete: 'off' });
  const o = Object.fromEntries(Object.entries(B.options).map(([k, [text, hint, on]]) => [k, checkBox(text, hint, on)]));
  const row = (text, control, title = '') => [h('label', { for: control.id, text, title }), control];
  taskDialog(where, {
    kind: 'backup', title: B.title, text: B.text,
    nodes: [...row(B.type, type), ...row(B.compression, compression), ...row(B.folder, folder, B.folderTitle),
      ...row(B.encryption, certificate, B.encryptionTitle), ...Object.values(o).map((x) => x.label)],
    options: () => ({
      type: type.value, folder: folder.value, compression: compression.value, certificate: certificate.value,
      ...Object.fromEntries(Object.entries(o).map(([k, x]) => [k, x.on])),
    }),
    fill(x) {
      type.value = x.type; folder.value = x.folder; compression.value = x.compression;
      // A certificate that is gone stays chosen: without it the backup
      // would no longer be encrypted, and nobody would know.
      if (x.certificate) certificate.append(h('option', { value: x.certificate, text: B.withCertificate(x.certificate) }));
      certificate.value = x.certificate;
      Object.entries(o).forEach(([k, c]) => { c.box.checked = !!x[k]; });
    },
    rules() {
      o.copyOnly.box.disabled = type.value === 'diff';
      o.fullFirst.box.disabled = type.value !== 'log' || o.copyOnly.on;
    },
    job: () => `${B.title} (${B.types[type.value]})`,
    note(name) {
      const s = states.get(name);
      if (!s) return '';
      if (type.value === 'log' && s.recovery === 'SIMPLE') return B.simple;
      return s[type.value] ? B.last(s[type.value]) : B.never;
    },
    async load() {
      const x = await where.call('task.backup-info', {});
      states = new Map(x.databases.map((d) => [d.name, d]));
      if (!folder.value) folder.value = x.folder;
      compression.options[0].text = B.byServer(x.compression);
      certificate.append(...x.certificates.filter((c) => c !== certificate.value).map((c) => h('option', { value: c, text: B.withCertificate(c) })));
      certificate.disabled = certificate.options.length < 2;
    },
  });
}
