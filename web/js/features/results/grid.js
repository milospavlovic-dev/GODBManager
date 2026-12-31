import { h } from '../../core/dom.js';
import { copyText } from '../../core/clipboard.js';

// headerWidth fits a column name in the bold UI font of the header.
function headerWidth(name) {
  return Math.min(400, Math.max(50, (name || '(No column name)').length * 8.5 + 24));
}

// textWidth measures text in the grid's code font (for auto-fit).
let measureCtx = null;
function textWidth(s, font) {
  measureCtx ??= document.createElement('canvas').getContext('2d');
  measureCtx.font = font;
  return measureCtx.measureText(s).width;
}

// display shows line breaks and tabs as spaces, like the SSMS grid; copy
// keeps the original value.
const display = (v) => (/[\r\n\t]/.test(v) ? v.replace(/\r\n|[\r\n\t]/g, ' ') : v);

// The browser cannot draw an element of any height: Firefox stops at 17
// million pixels, Chrome at 33 (1.5 million rows). A higher grid moves by
// more than the scroll bar says.
const MAX_HEIGHT = 15e6;

// Virtual grid v1: renders only the visible rows of a result set, so a
// million rows stay cheap. Values are display strings or null (NULL).
export class Grid {
  constructor(parent, columns) {
    this.columns = columns;
    this.rows = [];
    this.rowH = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--row-h')) || 22;
    this.sel = null; // {r, c}
    this.widths = columns.map((c) => headerWidth(c.name));
    this.numW = 50;

    this.head = h('div', { class: 'g-head' });
    this.body = h('div', { class: 'g-body' });
    this.el = h('div', { class: 'grid', tabindex: '0', role: 'grid', 'aria-rowcount': '0' }, this.head, this.body);
    parent.append(this.el);
    this.renderHead();
    this.el.addEventListener('scroll', () => this.schedule());
    this.el.addEventListener('mousedown', (e) => this.onClick(e));
    this.el.addEventListener('keydown', (e) => this.onKey(e));
    new ResizeObserver(() => this.render()).observe(this.el);
  }

  addRows(rows) {
    const first = this.rows.length === 0;
    for (const r of rows) this.rows.push(r);
    if (first) this.fitWidths(rows.slice(0, 100));
    this.numW = Math.max(50, String(this.rows.length).length * 8 + 16);
    this.el.setAttribute('aria-rowcount', String(this.rows.length));
    this.schedule();
  }

  fitWidths(sample) {
    for (let c = 0; c < this.columns.length; c++) {
      let max = 0;
      for (const r of sample) {
        const v = r[c] === null ? 4 : r[c].length;
        if (v > max) max = v;
      }
      this.widths[c] = Math.min(400, Math.max(headerWidth(this.columns[c].name), max * 8 + 16));
    }
    this.renderHead();
  }

  renderHead() {
    const cells = [h('div', { class: 'g-cell g-rownum', style: { width: this.numW + 'px' } })];
    this.columns.forEach((c, i) => {
      const grip = h('span', { class: 'g-resize', 'aria-hidden': 'true', title: 'Drag to resize, double-click to fit' });
      grip.addEventListener('pointerdown', (e) => this.startResize(e, i, grip));
      grip.addEventListener('dblclick', (e) => { e.stopPropagation(); this.autoFit(i); });
      cells.push(h('div', {
        class: 'g-cell', role: 'columnheader', title: `${c.name} (${c.type}${c.nullable ? ', null' : ', not null'})`,
        style: { width: this.widths[i] + 'px' },
      }, h('span', { class: 'g-htext', text: c.name || '(No column name)' }), grip));
    });
    this.head.replaceChildren(...cells);
    this.totalW = this.numW + this.widths.reduce((a, b) => a + b, 0);
    this.head.style.width = this.totalW + 'px';
  }

  startResize(e, i, grip) {
    e.preventDefault();
    e.stopPropagation();
    grip.setPointerCapture(e.pointerId);
    const x0 = e.clientX, w0 = this.widths[i];
    const move = (ev) => { this.setWidth(i, w0 + ev.clientX - x0); };
    const up = () => { grip.removeEventListener('pointermove', move); grip.removeEventListener('pointerup', up); };
    grip.addEventListener('pointermove', move);
    grip.addEventListener('pointerup', up);
  }

  setWidth(i, w) {
    this.widths[i] = Math.max(24, Math.round(w));
    this.renderHead();
    this.render();
  }

  // autoFit sizes a column to its longest value among the loaded rows, as a
  // double-click on the header edge does in SSMS.
  autoFit(i) {
    const font = getComputedStyle(this.el).font || '13px monospace';
    let max = textWidth(this.columns[i].name || '(No column name)', 'bold ' + font);
    const n = Math.min(this.rows.length, 20000);
    for (let r = 0; r < n; r++) {
      const v = this.rows[r][i];
      if (v !== null && v.length * 4 > max) max = Math.max(max, textWidth(display(v.length > 4000 ? v.slice(0, 4000) : v), font));
    }
    this.setWidth(i, Math.min(max + 18, 4000));
  }

  // ratio is how much the rows move for one pixel of the scroll bar.
  get ratio() {
    const full = this.rows.length * this.rowH;
    if (full <= MAX_HEIGHT) return 1;
    const view = this.el.clientHeight - this.rowH;
    return (full - view) / (MAX_HEIGHT - view);
  }

  // top is the place in the rows that is at the upper edge.
  get top() { return this.el.scrollTop * this.ratio; }
  set top(y) { this.el.scrollTop = y / this.ratio; }

  schedule() {
    if (this.pending) return;
    this.pending = true;
    requestAnimationFrame(() => { this.pending = false; this.render(); });
  }

  render() {
    if (!this.el.clientWidth) return; // hidden: drawn when it is shown
    if (this.lastNumW !== this.numW) { this.lastNumW = this.numW; this.renderHead(); }
    this.body.style.height = Math.min(this.rows.length * this.rowH, MAX_HEIGHT) + 'px';
    this.body.style.width = this.totalW + 'px';
    const at = this.top, shift = this.ratio === 1 ? 0 : this.el.scrollTop - at;
    const top = Math.max(0, at - this.rowH);
    const first = Math.floor(top / this.rowH);
    const visible = Math.ceil(this.el.clientHeight / this.rowH) + 2;
    const last = Math.min(this.rows.length, first + visible);
    const [c1, c2, left] = this.visibleColumns();
    this.firstC = c1;
    const frag = document.createDocumentFragment();
    for (let r = first; r < last; r++) {
      const row = this.rows[r];
      const cells = [h('div', { class: 'g-cell g-rownum', style: { width: this.numW + 'px' }, text: String(r + 1) })];
      for (let c = c1; c < c2; c++) {
        const v = row[c];
        const selected = this.sel && this.sel.r === r && this.sel.c === c;
        cells.push(h('div', {
          class: 'g-cell' + (v === null ? ' null' : '') + (selected ? ' selected' : ''),
          'data-r': r, 'data-c': c, style: { width: this.widths[c] + 'px', marginLeft: c === c1 && left ? left + 'px' : null }, text: v === null ? 'NULL' : display(v),
          title: v !== null && v.length * 7 > this.widths[c] ? (v.length > 2000 ? v.slice(0, 2000) + '…' : v) : null,
        }));
      }
      frag.append(h('div', { class: 'g-row', role: 'row', style: { top: r * this.rowH + shift + 'px' } }, cells));
    }
    this.body.replaceChildren(frag);
  }

  // visibleColumns gives the first column to draw, the one after the last,
  // and the width of those before the first: a table can have 1024.
  visibleColumns() {
    const from = this.el.scrollLeft - 200, to = this.el.scrollLeft + this.el.clientWidth + 200, n = this.columns.length;
    let c1 = 0, left = 0, x = 0;
    while (c1 < n - 1 && left + this.widths[c1] < from) left += this.widths[c1++];
    let c2 = c1;
    for (x = left; c2 < n && x < to; c2++) x += this.widths[c2];
    return [c1, Math.max(c2, Math.min(n, c1 + 1)), left];
  }

  // cellOf is the drawn cell of a column in a drawn row, or undefined.
  cellOf(row, c) { return c < this.firstC ? undefined : row.children[c - this.firstC + 1]; }

  onClick(e) {
    const cell = e.target.closest('.g-cell[data-r]');
    if (!cell) return;
    this.takeFocus(e);
    this.sel = { r: +cell.dataset.r, c: +cell.dataset.c };
    this.render();
  }

  // takeFocus: drawing the rows again removes the clicked cell, and with it
  // the browser would drop the focus.
  takeFocus(e) {
    e.preventDefault();
    this.el.focus({ preventScroll: true });
  }

  onKey(e) {
    if (!this.sel) return;
    const moves = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] };
    if (moves[e.key]) {
      e.preventDefault();
      const [dr, dc] = moves[e.key];
      this.sel.r = Math.max(0, Math.min(this.rows.length - 1, this.sel.r + dr));
      this.sel.c = Math.max(0, Math.min(this.columns.length - 1, this.sel.c + dc));
      const y = this.sel.r * this.rowH;
      if (y < this.top + this.rowH) this.top = y - this.rowH;
      else if (y > this.top + this.el.clientHeight - 2 * this.rowH) this.top = y - this.el.clientHeight + 2 * this.rowH;
      this.render();
    } else if ((e.ctrlKey || e.metaKey) && e.key === 'c') {
      e.preventDefault();
      this.copy();
    }
  }

  copy() {
    const v = this.rows[this.sel.r][this.sel.c];
    copyText(v === null ? 'NULL' : v).catch(() => {});
  }
}
