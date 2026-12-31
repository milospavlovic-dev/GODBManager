import { Grid } from './grid.js';
import { h } from '../../core/dom.js';
import { copyText } from '../../core/clipboard.js';
import { inPieces, linkOf } from '../document/format.js';

const PAGE_EDGE = 50; // ms between steps while dragging outside the grid

// ResultGrid is the grid of query results: a range of cells, rows or columns
// can be selected and copied, as in SSMS. sel is the active cell and anchor
// the other corner of the range.
export class ResultGrid extends Grid {
  // onError(kind) hears when a copy did not work: 'big' or 'clipboard'.
  // onOpen(r, c, guess) shows one value in a tab of its own; guess says that
  // only XML and JSON should.
  constructor(parent, columns, onError, onOpen) {
    super(parent, columns);
    this.onError = onError;
    this.onOpen = onOpen;
    this.links = columns.map(linkOf);
    this.pieces = columns.length === 1 && !!inPieces(columns[0]);
    this.anchor = null;
    this.el.setAttribute('aria-multiselectable', 'true');
  }

  // range is the selection as { r1, r2, c1, c2 }, inclusive, or null.
  get range() {
    if (!this.sel || !this.rows.length) return null;
    const a = this.anchor || this.sel, b = this.sel;
    return { r1: Math.min(a.r, b.r), r2: Math.max(a.r, b.r), c1: Math.min(a.c, b.c), c2: Math.max(a.c, b.c) };
  }

  // addRows puts the pieces of FOR XML and FOR JSON together: it is one
  // value, whatever number of rows the server sends it in.
  addRows(rows) {
    if (!this.pieces || !rows.length) { super.addRows(rows); return; }
    const text = rows.map((r) => r[0] ?? '').join('');
    if (!this.rows.length) super.addRows([[text]]);
    else { this.rows[0][0] += text; this.schedule(); }
  }

  render() {
    super.render();
    const g = this.range;
    for (let c = 0; c < this.links.length; c++) {
      if (!this.links[c]) continue;
      for (const row of this.body.children) {
        const cell = this.cellOf(row, c);
        if (cell && !cell.classList.contains('null')) cell.replaceChildren(h('span', { class: 'g-link', text: cell.textContent }));
      }
    }
    for (const row of this.body.children) {
      const r = +row.children[1]?.dataset.r;
      row.children[0].dataset.row = r;
      if (!g || r < g.r1 || r > g.r2) continue;
      const end = Math.min(g.c2, this.firstC + row.children.length - 2);
      for (let c = Math.max(g.c1, this.firstC); c <= end; c++) this.cellOf(row, c).classList.add('selected');
      if (r === this.sel.r) this.cellOf(row, this.sel.c)?.classList.add('active');
    }
  }

  setRange(anchor, sel) {
    this.anchor = anchor;
    this.sel = sel;
    this.render();
  }

  onClick(e) {
    if (e.target.closest('.g-resize') || !this.columns.length) return;
    const lastR = this.rows.length - 1, lastC = this.columns.length - 1;
    const cell = e.target.closest('.g-cell');
    if (!cell || lastR < 0) return;
    const inHead = this.head.contains(cell);
    let kind, r = 0, c = 0;
    if (inHead) {
      c = [...this.head.children].indexOf(cell) - 1;
      kind = c < 0 ? 'all' : 'columns';
    } else if (cell.dataset.r !== undefined) {
      kind = 'cells'; r = +cell.dataset.r; c = +cell.dataset.c;
    } else { kind = 'rows'; r = +cell.dataset.row; }
    this.takeFocus(e);
    const g = this.range;
    // A right click on the selection keeps it for the menu.
    if (e.button === 2 && g && (kind === 'columns' ? c >= g.c1 && c <= g.c2 && g.r1 === 0 && g.r2 === lastR
      : kind === 'rows' ? r >= g.r1 && r <= g.r2 && g.c1 === 0 && g.c2 === lastC
        : kind === 'cells' && r >= g.r1 && r <= g.r2 && c >= g.c1 && c <= g.c2)) return;
    if (kind === 'all') { this.setRange({ r: lastR, c: lastC }, { r: 0, c: 0 }); return; }
    const from = e.shiftKey && this.anchor ? this.anchor : { r, c };
    const to = (r2, c2) => {
      if (kind === 'columns') this.setRange({ r: lastR, c: from.c }, { r: 0, c: c2 });
      else if (kind === 'rows') this.setRange({ r: from.r, c: lastC }, { r: r2, c: 0 });
      else this.setRange(from, { r: r2, c: c2 });
    };
    to(r, c);
    if (e.button !== 0) return;
    // A link opens with a click, any other cell with a double click. The
    // browser sends no dblclick here, for the cells are drawn again.
    const link = !!e.target.closest('.g-link');
    const opens = kind === 'cells' && !e.shiftKey && !e.ctrlKey && (link ? e.detail === 1 : e.detail === 2);
    this.drag(to, opens && (() => this.onOpen?.(r, c, !link)));
  }

  // drag follows the mouse until the button goes up; outside the grid it
  // scrolls. onClick is for a press on a link that was not a drag.
  drag(to, onClick) {
    let x, y, timer = 0, last = '', cells = 0;
    const step = () => {
      const box = this.el.getBoundingClientRect();
      const right = box.left + this.el.clientWidth, bottom = box.top + this.el.clientHeight;
      const dy = y < box.top + this.rowH ? -1 : y > bottom ? 1 : 0;
      const dx = x < box.left + this.numW && this.el.scrollLeft > 0 ? -1 : x > right ? 1 : 0;
      if (dy) this.top += dy * this.rowH * 2;
      if (dx) this.el.scrollLeft += dx * 40;
      const cy = Math.max(box.top + this.rowH, Math.min(bottom - 1, y)), cx = Math.max(box.left + this.numW, Math.min(right - 1, x));
      const r = Math.max(0, Math.min(this.rows.length - 1, Math.floor((cy - box.top - this.rowH + this.top) / this.rowH)));
      const c = this.columnAt(cx - box.left + this.el.scrollLeft);
      if (last !== r + '/' + c) { last = r + '/' + c; cells++; to(r, c); }
      return dx || dy;
    };
    const move = (e) => {
      if (!(e.buttons & 1)) return up(); // released outside the window
      x = e.clientX; y = e.clientY;
      clearInterval(timer);
      if (step()) timer = setInterval(step, PAGE_EDGE);
    };
    const up = (e) => {
      clearInterval(timer);
      document.removeEventListener('mousemove', move);
      document.removeEventListener('mouseup', up);
      if (onClick && cells < 2 && e?.type === 'mouseup' && this.el.contains(e.target)) onClick();
    };
    document.addEventListener('mousemove', move);
    document.addEventListener('mouseup', up);
  }

  columnAt(x) {
    let left = this.numW;
    for (let c = 0; c < this.columns.length; c++) {
      left += this.widths[c];
      if (x < left) return c;
    }
    return this.columns.length - 1;
  }

  // reveal scrolls until a cell can be seen.
  reveal({ r, c }) {
    const y = r * this.rowH, view = this.el.clientHeight - 2 * this.rowH;
    if (y < this.top) this.top = y;
    else if (y > this.top + view) this.top = y - view;
    let x = 0;
    for (let i = 0; i < c; i++) x += this.widths[i];
    const wide = this.el.clientWidth - this.numW;
    if (x < this.el.scrollLeft) this.el.scrollLeft = x;
    else if (x + this.widths[c] > this.el.scrollLeft + wide) this.el.scrollLeft = Math.min(x, x + this.widths[c] - wide);
  }

  onKey(e) {
    const ctrl = e.ctrlKey || e.metaKey;
    const lastR = this.rows.length - 1, lastC = this.columns.length - 1;
    if (e.altKey || lastR < 0 || lastC < 0) return;
    const k = e.key.toLowerCase();
    if (ctrl && k === 'a') this.setRange({ r: lastR, c: lastC }, { r: 0, c: 0 });
    else if (ctrl && k === 'c') this.copy(e.shiftKey);
    else if (k === 'enter' && !ctrl && this.sel) this.onOpen?.(this.sel.r, this.sel.c);
    else {
      const { r, c } = this.sel || { r: 0, c: 0 };
      const page = Math.max(1, Math.floor(this.el.clientHeight / this.rowH) - 2);
      const to = { ArrowUp: [ctrl ? 0 : r - 1, c], ArrowDown: [ctrl ? lastR : r + 1, c], ArrowLeft: [r, ctrl ? 0 : c - 1], ArrowRight: [r, ctrl ? lastC : c + 1],
        PageUp: [r - page, c], PageDown: [r + page, c], Home: [ctrl ? 0 : r, 0], End: [ctrl ? lastR : r, lastC] }[e.key];
      if (!to) return;
      const sel = this.sel ? { r: Math.max(0, Math.min(lastR, to[0])), c: Math.max(0, Math.min(lastC, to[1])) } : { r: 0, c: 0 };
      this.setRange(e.shiftKey ? this.anchor || this.sel || sel : sel, sel);
      this.reveal(sel);
    }
    e.preventDefault();
  }

  // copy puts the selection on the clipboard with tabs between the values,
  // as Excel and SSMS paste it. One cell is copied exactly as it is; in a
  // range, a value with a tab or a line break is put in quotes, or it would
  // break the table.
  async copy(headers = false) {
    const g = this.range;
    if (!g) return;
    const field = (v) => (v === null ? 'NULL' : /[\t\r\n]/.test(v) ? '"' + v.replaceAll('"', '""') + '"' : v);
    const line = (row) => row.slice(g.c1, g.c2 + 1).map(field).join('\t');
    let text;
    try {
      if (!headers && g.r1 === g.r2 && g.c1 === g.c2) text = this.rows[g.r1][g.c1] ?? 'NULL';
      else {
        const lines = headers ? [line(this.columns.map((c) => c.name || '(No column name)'))] : [];
        for (let r = g.r1; r <= g.r2; r++) lines.push(line(this.rows[r]));
        text = lines.join('\r\n') + (lines.length > 1 ? '\r\n' : '');
      }
    } catch { this.onError?.('big'); return; } // longer than a string can be
    try { await copyText(text); } catch { this.onError?.('clipboard'); }
  }
}
