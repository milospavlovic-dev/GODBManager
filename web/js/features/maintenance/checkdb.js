import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { checkBox, taskDialog } from './dialog.js';

// checkDBDialog is Check Database Integrity. See taskDialog for where.
export function checkDBDialog(where) {
  const M = t.mt;
  const o = Object.fromEntries(Object.entries(M.checkdb).map(([k, [text, hint]]) => [k, checkBox(text, hint)]));
  const maxDop = h('input', { type: 'number', min: '0', max: '32767', value: '0', id: 'mt-dop' });
  taskDialog(where, {
    kind: 'checkdb', title: M.checkTitle, text: M.checkText,
    nodes: [...Object.values(o).map((x) => x.label), h('label', { class: 'gs-name', title: M.maxDopTitle }, 'MAXDOP', maxDop)],
    options: () => ({ ...Object.fromEntries(Object.entries(o).map(([k, x]) => [k, x.on])), maxDop: Number(maxDop.value) || 0 }),
    fill(x) { Object.entries(o).forEach(([k, c]) => { c.box.checked = !!x[k]; }); maxDop.value = x.maxDop; },
    rules() {
      o.extended.box.disabled = o.physicalOnly.box.checked || o.noIndex.box.checked;
      o.dataPurity.box.disabled = o.physicalOnly.box.checked;
      o.noIndex.box.disabled = o.extended.on;
    },
  });
}
