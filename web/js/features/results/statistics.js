import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';

const MAX_SHOWN = 200; // statements in the list; the totals have them all
const fmt = (n) => n.toLocaleString('en-US');

// addTo adds the numbers of one message to the row of its table. A
// columnstore table gets a second message, with its segments.
function addTo(tables, s) {
  let row = tables.get(s.table);
  if (!row) tables.set(s.table, row = { table: s.table, reads: 0, values: new Map() });
  row.reads += s.reads || 0;
  for (const v of s.values) row.values.set(v.name, (row.values.get(v.name) || 0) + v.value);
}

// StatisticsView shows the messages of SET STATISTICS IO and TIME as
// tables: the totals of the execution, then every statement.
export class StatisticsView {
  // lineText(line) gives the text of a line of the script that was run;
  // onLine(line) goes to it.
  constructor(el, { lineText, onLine }) {
    Object.assign(this, { el, lineText, onLine });
    this.clear();
  }

  clear() {
    this.count = 0;    // messages
    this.compile = 0;
    this.compiled = false;
    this.cpu = this.elapsed = 0;
    this.timed = false;
    this.tables = new Map();
    this.statements = [];
    this.skipped = 0;
    this.now = null;   // the statement whose messages are coming
    this.el.replaceChildren();
  }

  // add takes a message with stats. The reads of a statement come after its
  // rows, and its times after the reads.
  add(m, batch) {
    const s = m.stats;
    this.count++;
    this.stale = true;
    if (s.kind === 'compile') { this.compiled = true; this.compile += s.elapsed || 0; return; }
    const key = `${batch}/${m.proc || ''}/${m.line || 0}`;
    if (this.now?.key !== key) this.now = { key, line: m.line, proc: m.proc, tables: new Map(), time: null, listed: false };
    const st = this.now;
    if (s.kind === 'io') {
      addTo(this.tables, s);
      addTo(st.tables, s);
    } else {
      st.time = { cpu: s.cpu || 0, elapsed: s.elapsed || 0 };
      this.timed = true;
      // The time of EXECUTE has that of the statements in the procedure.
      if (!m.proc) { this.cpu += st.time.cpu; this.elapsed += st.time.elapsed; }
      this.now = null;
    }
    // Without reads or time (DECLARE, SET, IF) there is nothing to show.
    if (st.listed || !st.tables.size && !st.time.cpu && !st.time.elapsed) return;
    st.listed = true;
    if (this.statements.length < MAX_SHOWN) this.statements.push(st); else this.skipped++;
  }

  // next: something else came, so what follows is of another statement.
  next() { this.now = null; }

  render() {
    if (!this.stale) return;
    this.stale = false;
    const times = [];
    if (this.timed) times.push(t.stTimes(fmt(this.cpu), fmt(this.elapsed)));
    if (this.compiled) times.push(t.stCompile(fmt(this.compile)));
    this.el.replaceChildren(
      h('section', { class: 'stat-block' }, h('div', { class: 'stat-head' }, h('b', { text: t.stTotal }), h('span', { text: times.join(' · ') })), this.table(this.tables, true)),
      ...this.statements.map((s) => h('section', { class: 'stat-block' }, h('div', { class: 'stat-head' }, this.name(s), h('span', { text: s.time ? t.stTimes(fmt(s.time.cpu), fmt(s.time.elapsed)) : '' })), this.table(s.tables))),
      this.skipped ? h('div', { class: 'muted', text: t.stSkipped(MAX_SHOWN, this.skipped) }) : '');
  }

  name(s) {
    if (s.proc) return h('span', { text: t.stProc(s.proc, s.line) });
    const text = (this.lineText(s.line) || '').trim();
    return h('button', { class: 'stat-line', title: t.stGoTo, onclick: () => this.onLine(s.line) }, t.stLine(s.line), h('code', { text: text.length > 90 ? text.slice(0, 90) + '…' : text }));
  }

  // table leaves out the columns with zeros only, but for the first two:
  // scan count and logical reads.
  table(tables, total = false) {
    if (!tables.size) return null;
    const rows = [...tables.values()].sort((a, b) => b.reads - a.reads);
    const names = [];
    const sums = new Map();
    for (const r of rows) for (const [n, v] of r.values) { if (!sums.has(n)) names.push(n); sums.set(n, (sums.get(n) || 0) + v); }
    const cols = names.filter((n, i) => i < 2 || sums.get(n) > 0);
    const all = rows.reduce((a, r) => a + r.reads, 0);
    const share = (v) => (all ? (v / all * 100).toFixed(1) + '%' : '');
    const cell = (v, cls = null) => h('td', { class: 'num' + (cls ? ' ' + cls : ''), text: v === undefined ? '' : fmt(v) });
    return h('table', { class: 'stat-table' },
      h('thead', {}, h('tr', {}, h('th', { text: t.stTable }), cols.map((n) => h('th', { class: 'num', text: n[0].toUpperCase() + n.slice(1) })), h('th', { class: 'num', text: t.stShare }))),
      h('tbody', {}, rows.map((r) => h('tr', {}, h('td', { text: r.table }), cols.map((n) => cell(r.values.get(n), r.values.get(n) === 0 ? 'zero' : null)), h('td', { class: 'num', text: share(r.reads) })))),
      total || rows.length > 1 ? h('tfoot', {}, h('tr', {}, h('td', { text: t.stSum }), cols.map((n) => cell(sums.get(n))), h('td', {}))) : null);
  }
}
