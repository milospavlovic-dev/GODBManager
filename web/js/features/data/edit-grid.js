import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { Grid } from '../results/grid.js';

// EditGrid is the result grid with editing. Nothing is sent from here: it
// keeps the changes until DataTab turns them into a script. meta[r] goes
// with rows[r]: {old, set: Map(column → value), isNew, deleted, error, long}.
// The last row is always the empty one for a new record, as in SSMS.
export class EditGrid extends Grid {
  constructor(parent, data, onEdit) {
    super(parent, data.columns);
    this.data = data;
    this.onEdit = onEdit;
    this.editor = null;
    this.rowSel = false;
    this.el.classList.add('edit');
    this.meta = data.rows.map((old) => ({ old, set: new Map(), long: new Set() }));
    for (const [r, c] of data.long) this.meta[r].long.add(c);
    this.addRows(data.rows.map((r) => [...r]));
    this.addBlank();
    this.sel = { r: 0, c: 0 };
    this.el.addEventListener('paste', (e) => {
      if (this.editor || !this.sel) return;
      e.preventDefault();
      // One value goes into the cell; the line end a copied cell has is not part of it.
      const text = e.clipboardData.getData('text/plain').replace(/\r?\n$/, '');
      this.setValue(this.sel.r, this.sel.c, text === 'NULL' ? null : text);
    });
  }

  renderHead() {
    super.renderHead();
    this.columns.forEach((c, i) => {
      const el = this.head.children[i + 1];
      if (c.key) el.querySelector('.g-htext').textContent = '⚷ ' + c.name;
      if (c.readOnly) { el.classList.add('ro'); el.title += '\n' + c.readOnly; }
    });
  }

  addBlank() {
    this.rows.push(this.columns.map(() => null));
    this.meta.push({ old: null, set: new Map(), isNew: true, blank: true, long: new Set() });
    this.schedule();
  }

  // why a cell cannot be edited, or '' if it can.
  locked(r, c) {
    const m = this.meta[r], col = this.columns[c];
    if (m.deleted) return t.edRowDeleted;
    if (col.readOnly) return col.readOnly;
    if (m.long.has(c)) return t.edTooLong;
    if (!m.isNew && !this.data.keyed) return t.edNoKey;
    return '';
  }

  render() {
    super.render();
    for (const row of this.body.children) {
      const cells = row.children;
      const r = +cells[1]?.dataset.r;
      const m = this.meta[r];
      if (!m) continue;
      row.classList.toggle('deleted', !!m.deleted);
      row.classList.toggle('new', !!m.isNew && !m.blank);
      row.classList.toggle('bad', !!m.error);
      const num = cells[0];
      num.dataset.row = r;
      if (m.error) num.title = m.error;
      if (this.rowSel && this.sel?.r === r) num.classList.add('selected');
      num.textContent = m.blank ? '*' : m.deleted ? '✕' : m.isNew ? '+' : m.set.size ? '✎' : String(r + 1);
      for (let c = 0; c < this.columns.length; c++) {
        const cell = this.cellOf(row, c);
        if (!cell) continue;
        if (this.locked(r, c)) cell.classList.add('ro');
        if (m.set.has(c)) cell.classList.add('changed');
        else if (m.isNew) {
          // Not set: the server gives the default, not necessarily NULL.
          const col = this.columns[c];
          cell.textContent = m.blank ? '' : col.identity || col.readOnly || col.hasDefault ? t.edDefault : 'NULL';
          cell.classList.toggle('null', !m.blank);
        }
      }
    }
  }

  onClick(e) {
    if (this.editor?.el.contains(e.target)) return;
    this.commit();
    const num = e.target.closest('.g-rownum[data-row]');
    this.rowSel = !!num;
    if (num) { this.takeFocus(e); this.sel = { r: +num.dataset.row, c: 0 }; this.render(); } else super.onClick(e);
    this.onEdit();
    // Not dblclick: the first press draws the cell again, so the browser sees
    // two different elements and sends none.
    if (!num && e.detail === 2 && e.button === 0 && e.target.closest('.g-cell[data-r]')) this.edit();
  }

  // edit opens the cell; text replaces the value when typing started it.
  edit(text = null) {
    if (!this.sel || this.editor) return;
    const { r, c } = this.sel;
    const why = this.locked(r, c);
    if (why) { this.onEdit(why); return; }
    this.rowSel = false;
    const value = this.rows[r][c];
    let left = this.numW;
    for (let i = 0; i < c; i++) left += this.widths[i];
    const lines = Math.min(8, (value || '').split('\n').length);
    const ta = h('textarea', { class: 'g-editor', spellcheck: 'false', wrap: 'off', 'aria-label': this.columns[c].name,
      style: { left: left + 'px', top: (r + 1) * this.rowH + 'px', width: Math.max(this.widths[c], 90) + 'px', height: Math.max(1, lines) * this.rowH + 'px' } });
    ta.value = text ?? value ?? '';
    this.editor = { el: ta, r, c, start: value === null ? null : ta.value, typed: text !== null };
    if (text !== null) this.editor.start = value === null ? null : value.replace(/\r\n?/g, '\n');
    ta.addEventListener('keydown', (e) => this.onEditorKey(e));
    ta.addEventListener('input', () => { this.editor.typed = true; });
    ta.addEventListener('blur', () => this.commit());
    this.el.append(ta); // beside the rows: they are drawn again on every scroll
    ta.focus({ preventScroll: true });
    if (text === null) ta.select();
  }

  onEditorKey(e) {
    e.stopPropagation();
    const ctrl = e.ctrlKey || e.metaKey;
    if (e.key === 'Escape') { e.preventDefault(); this.cancelEdit(); }
    else if (e.key === 'Enter' && e.shiftKey) { /* a line break in the value */ }
    else if (e.key === 'Enter') { e.preventDefault(); this.commit(); this.move(1, 0); }
    else if (e.key === 'Tab') { e.preventDefault(); this.commit(); this.move(0, e.shiftKey ? -1 : 1); }
    else if (ctrl && e.key === '0') { e.preventDefault(); const { r, c } = this.editor; this.cancelEdit(); this.setValue(r, c, null); }
    else if (ctrl && e.key.toLowerCase() === 's') { e.preventDefault(); this.commit(); this.onEdit('', 'save'); }
  }

  closeEditor() {
    const ed = this.editor;
    this.editor = null; // first: removing the textarea fires blur
    ed?.el.remove();
    this.el.focus({ preventScroll: true });
    return ed;
  }

  cancelEdit() { if (this.editor) this.closeEditor(); }

  commit() {
    if (!this.editor) return;
    const text = this.editor.el.value;
    const { r, c, start, typed } = this.closeEditor();
    if (!typed || text === start) return; // also keeps NULL when nothing was typed
    const col = this.columns[c];
    // As in SSMS: NULL typed in capitals is no value, not a word.
    if (text === 'NULL' || text === '' && !col.text) { this.setValue(r, c, null); return; }
    // The browser turns CR LF into LF; give the value its own line ends back.
    const old = this.rows[r][c];
    this.setValue(r, c, old?.includes('\r\n') ? text.replace(/\n/g, '\r\n') : text);
  }

  setValue(r, c, v) {
    const why = this.locked(r, c);
    if (why) { this.onEdit(why); return; }
    const m = this.meta[r];
    if (m.isNew) {
      m.set.set(c, v);
      if (m.blank) { m.blank = false; this.addBlank(); }
    } else if (v === m.old[c]) m.set.delete(c);
    else m.set.set(c, v);
    m.error = '';
    this.rows[r][c] = v;
    this.render();
    this.onEdit();
  }

  // toggleDelete marks the row for deletion, or takes the mark back; a new
  // row simply goes away.
  toggleDelete() {
    this.commit();
    if (!this.sel) return;
    const { r } = this.sel, m = this.meta[r];
    if (m.blank) return;
    if (m.isNew) { this.rows.splice(r, 1); this.meta.splice(r, 1); this.el.setAttribute('aria-rowcount', String(this.rows.length)); }
    else if (!this.data.keyed) { this.onEdit(t.edNoKey); return; }
    else m.deleted = !m.deleted;
    m.error = '';
    this.render();
    this.onEdit();
  }

  // revertRow gives the row its read values back.
  revertRow() {
    if (!this.sel) return;
    const { r } = this.sel, m = this.meta[r];
    if (m.isNew) { if (!m.blank) this.toggleDelete(); return; }
    this.rows[r] = [...m.old];
    m.set.clear();
    m.deleted = false;
    m.error = '';
    this.render();
    this.onEdit();
  }

  move(dr, dc) {
    let { r, c } = this.sel;
    c += dc;
    if (c >= this.columns.length) { c = 0; dr = 1; } else if (c < 0) { c = this.columns.length - 1; dr = -1; }
    this.select(Math.max(0, Math.min(this.rows.length - 1, r + dr)), c);
  }

  select(r, c) {
    this.sel = { r, c };
    const y = r * this.rowH, view = this.el.clientHeight - 2 * this.rowH;
    if (y < this.el.scrollTop) this.el.scrollTop = y;
    else if (y > this.el.scrollTop + view) this.el.scrollTop = y - view;
    let x = this.numW;
    for (let i = 0; i < c; i++) x += this.widths[i];
    if (x - this.numW < this.el.scrollLeft) this.el.scrollLeft = x - this.numW;
    else if (x + this.widths[c] > this.el.scrollLeft + this.el.clientWidth) this.el.scrollLeft = Math.min(x - this.numW, x + this.widths[c] - this.el.clientWidth);
    this.render();
    this.onEdit();
  }

  onKey(e) {
    if (this.editor || !this.sel) return;
    const ctrl = e.ctrlKey || e.metaKey;
    if (ctrl && e.key === '0') { e.preventDefault(); this.setValue(this.sel.r, this.sel.c, null); }
    else if (e.key === 'F2' || e.key === 'Enter') { e.preventDefault(); this.edit(); }
    else if (e.key === 'Tab') { e.preventDefault(); this.move(0, e.shiftKey ? -1 : 1); }
    else if (e.key === 'Escape') { e.preventDefault(); this.revertRow(); }
    else if (e.key === 'Delete' && (this.rowSel || ctrl)) { e.preventDefault(); this.toggleDelete(); }
    else if (e.key.startsWith('Arrow')) {
      e.preventDefault();
      this.rowSel = false;
      const d = { ArrowUp: [-1, 0], ArrowDown: [1, 0], ArrowLeft: [0, -1], ArrowRight: [0, 1] }[e.key];
      const c = Math.max(0, Math.min(this.columns.length - 1, this.sel.c + d[1]));
      this.select(Math.max(0, Math.min(this.rows.length - 1, this.sel.r + d[0])), c);
    } else if (e.key.length === 1 && !ctrl && !e.altKey) { e.preventDefault(); this.edit(e.key); }
    else super.onKey(e);
  }

  // changes lists the pending changes for the server; rowOf says which row
  // each one is.
  changes() {
    const list = [], rowOf = [];
    this.meta.forEach((m, r) => {
      const set = Object.fromEntries([...m.set].map(([c, v]) => [this.columns[c].name, v]));
      if (m.isNew) { if (m.blank) return; list.push({ kind: 'insert', set }); }
      else if (m.deleted) list.push({ kind: 'delete', old: m.old, long: [...m.long] });
      else if (m.set.size) list.push({ kind: 'update', old: m.old, long: [...m.long], set });
      else return;
      rowOf.push(r);
    });
    return { list, rowOf };
  }

  markError(r, text) {
    this.meta.forEach((m, i) => { m.error = i === r ? text : ''; });
    if (r >= 0) this.select(r, this.sel?.c || 0); else this.render();
  }
}
