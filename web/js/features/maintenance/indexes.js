import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { checkBox, taskDialog } from './dialog.js';

// indexDialog is Indexes and Statistics. See taskDialog for where.
export function indexDialog(where) {
  const M = t.mt, I = M.indexes;
  const number = (id, value, max) => h('input', { type: 'number', id, min: '0', max: String(max), value: String(value) });
  const reorganize = number('mt-reorganize', 5, 100), rebuild = number('mt-rebuild', 30, 100);
  const minPages = number('mt-pages', 1000, 1e9), minutes = number('mt-minutes', 0, 100000), maxDop = number('mt-dop', 0, 32767);
  const statistics = h('select', { id: 'mt-stats' }, Object.entries(I.sets).map(([value, text]) => h('option', { value, text })));
  statistics.value = 'modified';
  const o = Object.fromEntries(Object.entries(I.options).map(([k, [text, hint]]) => [k, checkBox(text, hint)]));
  const online = !!where.features?.onlineIndex;
  o.online.box.checked = online;
  if (!online) o.online.label.title = I.noOnline;
  const n = (input) => Number(input.value) || 0;
  const row = (text, control, title = '') => [h('label', { for: control.id, text, title }), control];
  taskDialog(where, {
    kind: 'indexes', title: I.title, text: I.text,
    nodes: [...row(I.reorganize, reorganize, I.neverTitle), ...row(I.rebuild, rebuild, I.neverTitle),
      ...row(I.minPages, minPages, I.minPagesTitle), ...row(I.minutes, minutes, I.minutesTitle),
      ...row(I.statistics, statistics), ...Object.values(o).map((x) => x.label),
      h('label', { class: 'gs-check', title: M.maxDopTitle }, 'MAXDOP', maxDop)],
    options: () => ({
      reorganize: n(reorganize), rebuild: n(rebuild), minPages: n(minPages), minutes: n(minutes), maxDop: n(maxDop),
      statistics: statistics.value, ...Object.fromEntries(Object.entries(o).map(([k, x]) => [k, x.on])),
    }),
    fill(x) {
      reorganize.value = x.reorganize; rebuild.value = x.rebuild; minPages.value = x.minPages; minutes.value = x.minutes;
      maxDop.value = x.maxDop; statistics.value = x.statistics;
      Object.entries(o).forEach(([k, c]) => { c.box.checked = !!x[k]; });
    },
    rules() {
      o.online.box.disabled = !online || !n(rebuild);
      o.sortInTempdb.box.disabled = !n(rebuild);
      o.fullScan.box.disabled = !statistics.value;
    },
  });
}
