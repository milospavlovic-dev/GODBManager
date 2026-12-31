import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';

const MAX_ROWS = 50000; // of one execution; the page holds all of the text
const CHUNK = 500;      // lines in one element; the browser skips those out of view

// longest line of a value, for the width of its column
const widthOf = (v) => (v.includes('\n') ? Math.max(...v.split('\n').map((x) => x.replace(/\r$/, '').length)) : v.length);
const lastLine = (v) => v.length - v.lastIndexOf('\n') - 1;

// textTable formats a result set as SSMS does in Results to Text: values in
// columns with blanks between them. It gives { lines, cut }; max is the most
// characters of a value. Unlike SSMS a column is as wide as its values, not
// as its type.
export function textTable(columns, rows, max) {
  let cut = 0;
  const cells = rows.map((r) => r.map((v) => {
    if (v === null) return 'NULL';
    if (v.length <= max) return v;
    cut++;
    return v.slice(0, max);
  }));
  const names = columns.map((c) => c.name || '');
  const widths = names.map((n, c) => {
    let w = Math.max(n.length, 1);
    for (const r of cells) { const x = widthOf(r[c]); if (x > w) w = x; }
    return w;
  });
  const end = widths.length - 1;
  const line = (r) => r.map((v, c) => (c === end ? v : v + ' '.repeat(Math.max(0, widths[c] - lastLine(v))))).join(' ');
  return { lines: [line(names), widths.map((w) => '-'.repeat(w)).join(' '), ...cells.map(line)], cut };
}

// TextResults shows an execution as text, with the messages where they came.
export class TextResults {
  constructor(parent, max) {
    this.max = max;
    this.left = MAX_ROWS;
    this.el = h('div', { class: 'messages text-results', tabindex: '0', role: 'document', 'aria-label': t.results });
    this.el.addEventListener('keydown', (e) => {
      if (!(e.ctrlKey || e.metaKey) || e.key.toLowerCase() !== 'a') return;
      e.preventDefault(); // this text, not the page
      getSelection().selectAllChildren(this.el);
    });
    parent.append(this.el);
  }

  resultSet(columns) {
    this.flush();
    this.set = { columns, rows: [], skipped: 0 };
  }

  rows(list) {
    if (!this.set) return;
    const take = list.length <= this.left ? list : list.slice(0, this.left);
    for (const r of take) this.set.rows.push(r);
    this.left -= take.length;
    this.set.skipped += list.length - take.length;
  }

  // flush writes the result set that is complete now.
  flush() {
    if (!this.set) return;
    const { columns, rows, skipped } = this.set;
    this.set = null;
    const { lines, cut } = textTable(columns, rows, this.max);
    for (let i = 0; i < lines.length; i += CHUNK) {
      const part = lines.slice(i, i + CHUNK);
      this.el.append(h('div', { class: 'text-rows', style: { containIntrinsicSize: `auto ${part.length * 1.5}em` }, text: part.join('\n') }));
    }
    if (skipped) this.note(t.textSkipped(MAX_ROWS, skipped));
    if (cut) this.note(t.textCut(cut, this.max));
    this.el.append(h('div', { text: '\n' }));
  }

  note(text) { this.el.append(h('div', { class: 'muted', text })); }

  message(text, cls) {
    this.flush();
    const line = h('div', { class: cls || null, text });
    this.el.append(line);
    return line;
  }
}
