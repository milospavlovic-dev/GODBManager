import { h } from '../../core/dom.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';

const MAX_SHOWN = 1000; // rows drawn; the filter finds the others

// LiveTable shows rows that are replaced every few seconds. The sort order,
// the selected row and the scroll position stay. A column is { name, title,
// get(row) for sorting and the filter, show(value, row) for the text, num,
// wide, cls(row), indent(row) }.
export class LiveTable {
  // key(row) tells rows apart; onSelect(row | null); onMenu(row, x, y);
  // sort is { c, down } or null for the order of the rows as they come.
  constructor(columns, { key, label, sort = null, fixed = false, onSelect = () => {}, onMenu = null, onOpen = null, rowClass = () => '', empty = '' }) {
    Object.assign(this, { columns, key, sort, fixed, onSelect, onMenu, onOpen, rowClass, empty });
    this.rows = [];
    this.shown = []; // of rows, those drawn
    this.words = [];
    this.selected = null; // a key
    this.head = h('tr');
    this.body = h('tbody');
    this.note = h('div', { class: 'am-note muted', role: 'status' });
    this.el = h('div', { class: 'am-table', tabindex: '0', role: 'region', 'aria-label': label },
      h('table', { class: 'stat-table' }, h('thead', {}, this.head), this.body), this.note);
    this.body.addEventListener('mousedown', (e) => { const r = this.rowAt(e); if (r) this.select(r); });
    this.body.addEventListener('dblclick', (e) => { const r = this.rowAt(e); if (r) this.onOpen?.(r); });
    this.body.addEventListener('contextmenu', (e) => {
      const r = this.rowAt(e);
      if (!r || !this.onMenu) return;
      e.preventDefault();
      this.select(r);
      this.onMenu(r, e.clientX, e.clientY);
    });
    this.el.addEventListener('keydown', (e) => this.onKey(e));
    this.drawHead();
  }

  rowAt(e) { const tr = e.target.closest('tr'); return tr && this.shown[tr.sectionRowIndex]; }
  get current() { return this.rows.find((r) => this.key(r) === this.selected) || null; }

  drawHead() {
    this.head.replaceChildren(...this.columns.map((c, i) => {
      const on = this.sort?.c === i;
      const cell = { class: c.num ? 'num' : null, title: c.title || null, scope: 'col', 'aria-sort': on ? (this.sort.down ? 'descending' : 'ascending') : null };
      if (this.fixed) return h('th', { ...cell, text: c.name });
      return h('th', cell, h('button', { text: c.name + (on ? (this.sort.down ? ' ▾' : ' ▴') : ''), onclick: () => {
        // Large numbers are what one looks for, so they come first.
        this.sort = { c: i, down: on ? !this.sort.down : !!c.num };
        this.drawHead();
        this.draw();
      } }));
    }));
  }

  set(rows) { this.rows = rows; this.draw(); }

  filter(text) { this.words = text.toLowerCase().split(/\s+/).filter(Boolean); this.draw(); }

  draw() {
    let list = this.rows;
    if (this.words.length) {
      list = list.filter((r) => {
        const all = this.columns.map((c) => c.get(r)).join('\n').toLowerCase();
        return this.words.every((w) => all.includes(w));
      });
    }
    if (this.sort) {
      const { c, down } = this.sort, get = this.columns[c].get;
      const cmp = (a, b) => (typeof a === 'number' && typeof b === 'number' ? a - b : String(a ?? '').localeCompare(String(b ?? '')));
      list = [...list].sort((a, b) => (down ? -1 : 1) * cmp(get(a), get(b)));
    }
    const found = list.length;
    this.shown = list.slice(0, MAX_SHOWN);
    this.body.replaceChildren(...this.shown.map((r) => h('tr', { class: this.rowClass(r) || null, 'aria-selected': String(this.key(r) === this.selected) },
      this.columns.map((c) => {
        const v = c.get(r), text = c.show ? c.show(v, r) : String(v ?? '');
        return h('td', { class: [c.num && 'num', c.wide && 'wide', c.cls?.(r)].filter(Boolean).join(' ') || null,
          title: c.wide && text.length > 40 ? text : null, style: c.indent ? { paddingLeft: 8 + c.indent(r) * 18 + 'px' } : null, text: c.wide ? text.replace(/\s+/g, ' ') : text });
      }))));
    this.note.textContent = !found ? (this.rows.length ? t.amNoMatch : this.empty) : found > MAX_SHOWN ? t.amFirst(MAX_SHOWN, found) : '';
  }

  select(row) {
    const key = row ? this.key(row) : null, changed = key !== this.selected;
    this.selected = key;
    [...this.body.rows].forEach((tr, i) => tr.setAttribute('aria-selected', String(this.key(this.shown[i]) === key)));
    if (changed) this.onSelect(row);
  }

  onKey(e) {
    if (e.target !== this.el) return; // a button of the head
    const i = this.shown.findIndex((r) => this.key(r) === this.selected);
    const last = this.shown.length - 1;
    const to = { ArrowDown: Math.min(last, i + 1), ArrowUp: Math.max(0, i - 1), Home: 0, End: last }[e.key];
    const row = this.shown[i];
    if (to !== undefined && last >= 0) {
      this.select(this.shown[to]);
      this.body.rows[to].scrollIntoView({ block: 'nearest' });
    } else if (row && this.onMenu && (e.key === 'ContextMenu' || (e.key === 'F10' && e.shiftKey))) {
      const r = this.body.rows[i].getBoundingClientRect();
      this.onMenu(row, r.left + 24, r.bottom);
    } else if (row && e.key === 'Enter') this.onOpen?.(row);
    else if (row && (e.ctrlKey || e.metaKey) && e.key === 'c' && !String(getSelection())) {
      copyText(this.columns.map((c) => String(c.get(row) ?? '').replace(/[\t\r\n]+/g, ' ')).join('\t')).catch(() => {});
    } else return;
    e.preventDefault();
  }
}
