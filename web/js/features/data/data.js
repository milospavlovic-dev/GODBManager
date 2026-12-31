import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { envOf } from '../../core/env.js';
import { EditGrid } from './edit-grid.js';
import { sure } from '../../ui/sure.js';

// DataTab is Edit Top 200 Rows (ADR-0017). Changes collect in the grid and
// are saved together: the server writes one script, the user sees it first,
// and it runs in one transaction. call(name, data) runs an explorer call.
export class DataTab {
  constructor({ id, profile, db, table, call, onChange, onScript, serverName }) {
    Object.assign(this, { id, profile, db, table, call, onChange, onScript, serverName });
    this.kind = 'data';
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.dirty = false;
    this.confirmClose = t.edConfirmClose;
    this.status = { text: t.edLoading, kind: '' };

    const b = (text, title, fn) => h('button', { text, title, onclick: fn });
    this.btnSave = b(t.edSave, t.edSaveTitle, () => this.save());
    this.btnDelete = b(t.edDelete, t.edDeleteTitle, () => { this.grid?.toggleDelete(); this.focus(); });
    this.btnNull = b(t.edNull, t.edNullTitle, () => {
      const s = this.grid?.sel;
      if (s) { this.grid.commit(); this.grid.setValue(s.r, s.c, null); }
      this.focus();
    });
    this.btnRevert = b(t.edRevert, t.edRevertTitle, () => { this.grid?.cancelEdit(); this.grid?.revertRow(); this.focus(); });
    this.btnReload = b(t.refresh, t.edRefreshTitle, () => this.reload());
    this.count = h('span', { class: 'muted' });
    // A press on the toolbar must not take the focus from the cell editor
    // before the button sees it.
    this.bar = h('div', { class: 'dg-bar' }, this.btnSave, h('span', { class: 'sep' }), this.btnDelete, this.btnNull, this.btnRevert,
      h('span', { class: 'sep' }), this.btnReload, this.count);
    this.notice = h('div', { class: 'dg-notice', hidden: true, role: 'status' });
    this.host = h('div', { class: 'data-host' });
    this.el = h('div', { class: 'workspace data-ws' }, this.bar, this.notice, this.host);
    this.update();
    this.load();
  }

  get title() { return `${this.table.schema}.${this.table.name}${this.dirty ? ' *' : ''} - ${this.serverName}.${this.db}`; }
  get label() { return `${t.edTitle} · ${this.db}`; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  focus() { (this.grid?.el || this.bar.querySelector('button')).focus({ preventScroll: true }); }
  execute() {} // F5 runs queries only; the rows are read again with Refresh
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() {}

  setStatus(text, kind = '') { this.status = { text, kind }; this.onChange(this, 'status'); }
  showNotice(text, error = false) {
    this.notice.textContent = text;
    this.notice.classList.toggle('error', error);
    this.notice.hidden = !text;
  }

  async reload() {
    this.grid?.commit();
    if (this.dirty && !await sure('discard', t.edConfirmRefresh, envOf(this.profile))) return;
    this.load();
  }

  async load() {
    if (this.loading) return;
    this.loading = true;
    this.setStatus(t.edLoading);
    try {
      const d = await this.call('data.rows', { id: this.table.id, schema: this.table.schema, object: this.table.name });
      this.table.id = d.id; // a table made again has another one
      this.host.replaceChildren();
      this.grid = new EditGrid(this.host, d, (why, act) => this.onEdit(why, act));
      this.totalRows = d.rows.length;
      const notes = [];
      if (!d.keyed) notes.push(t.edNoKeyNotice);
      if (d.noPermission) notes.push(t.edNoPermission);
      this.base = notes.join(' ');
      this.showNotice(this.base);
      this.setStatus(d.rows.length >= d.limit ? t.edFirstRows(d.limit) : t.edAllRows(d.rows.length));
      if (this.el.classList.contains('active') && !document.querySelector('dialog[open]')) this.focus();
    } catch (e) {
      this.setStatus(e.message, 'error');
      this.showNotice(e.message, true);
    }
    this.loading = false;
    this.update();
  }

  // why explains a refused edit.
  onEdit(why = '', act = '') {
    this.showNotice(why || this.base || '');
    this.update();
    if (act === 'save') this.save();
  }

  update() {
    const n = this.grid ? this.grid.changes().list.length : 0;
    const m = this.grid?.sel ? this.grid.meta[this.grid.sel.r] : null;
    this.btnSave.disabled = n === 0;
    this.btnDelete.disabled = !m || m.blank || (!m.isNew && !this.grid.data.keyed);
    this.btnDelete.textContent = m?.deleted ? t.edUndelete : t.edDelete;
    this.btnNull.disabled = !m || !!this.grid.locked(this.grid.sel.r, this.grid.sel.c);
    this.btnRevert.disabled = !m || (!m.deleted && !m.set.size && !(m.isNew && !m.blank));
    this.count.textContent = n ? t.edPending(n) : '';
    if (this.dirty !== n > 0) { this.dirty = n > 0; this.onChange(this, 'title'); }
  }

  async save() {
    if (this.saving || this.loading || !this.grid) return;
    this.grid.commit();
    const { list, rowOf } = this.grid.changes();
    if (!list.length) return;
    this.saving = true;
    const failed = (e) => {
      if (e.code !== 'change') return;
      const r = e.data?.index >= 0 ? rowOf[e.data.index] : -1;
      this.grid.markError(r, e.message);
    };
    try {
      const { script } = await this.call('data.script', { id: this.table.id, changes: list });
      const n = (k) => list.filter((c) => c.kind === k).length;
      const did = await scriptDialog({
        title: t.edSaveDialog(`${this.table.schema}.${this.table.name}`),
        text: t.edSummary(n('update'), n('insert'), n('delete')),
        script, env: envOf(this.profile),
        run: async () => {
          try { await this.call('data.apply', { id: this.table.id, changes: list, script }); } catch (e) { failed(e); throw e; }
        },
        onScript: (text) => this.onScript(this.profile, text),
      });
      if (did === 'run') {
        // They are in the table now: a second Save must not write them again.
        this.host.replaceChildren();
        this.grid = null;
        await this.load();
        if (this.grid) this.setStatus(t.edSaved(list.length));
        else this.showNotice(t.edSavedNotRead(list.length, this.notice.textContent), true);
      }
    } catch (e) {
      failed(e);
      this.showNotice(e.message, true);
    }
    this.saving = false;
  }
}
