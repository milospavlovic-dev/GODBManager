import { h } from '../../core/dom.js';
import { envOf } from '../../core/env.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { scriptDialog } from '../../ui/script-dialog.js';
import { onEscape } from '../../ui/escape.js';

// Database diagrams (ADR-0015): tables with their columns and the foreign
// keys between them, laid out on a canvas. Tables are moved with the mouse;
// the layout is saved in the database (dbo.godbm_diagrams) as JSON with
// table names, so it travels with backups. Showing only: schema changes
// from the diagram come later with the table designer (ADR-0007).

const SVG = 'http://www.w3.org/2000/svg';
const VIEWS = ['standard', 'names', 'keys', 'name'];
const tkey = (n) => n.schema + '.' + n.name;

// DiagramTab is a workspace tab with one diagram. call(name, data) runs an
// explorer call on the diagram's database and resolves with its data.
export class DiagramTab {
  constructor({ id, profile, db, diagram, call, onChange, onSaved, serverName }) {
    Object.assign(this, { id, profile, db, call, onChange, onSaved, serverName });
    this.kind = 'diagram';
    this.diagramId = diagram?.id || 0;
    this.name = diagram?.name || '';
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.dirty = false;
    this.confirmClose = t.dgConfirmClose;
    this.view = 'names';
    this.zoom = 1;
    this.tables = new Map(); // "schema.name" → {data, x, y, w, h, el}
    this.relations = [];
    this.adding = Promise.resolve();
    this.selected = new Set();
    this.status = { text: t.dgLoading, kind: '' };

    this.el = h('div', { class: 'workspace diagram-ws' });
    this.buildToolbar();
    this.svg = document.createElementNS(SVG, 'svg');
    this.svg.setAttribute('class', 'dg-lines');
    this.canvas = h('div', { class: 'dg-canvas' });
    this.canvas.append(this.svg);
    this.notice = h('div', { class: 'dg-notice', hidden: true });
    this.scroll = h('div', { class: 'dg-scroll', tabindex: '0' }, this.canvas);
    this.el.append(this.bar, this.notice, this.scroll);
    this.scroll.addEventListener('pointerdown', (e) => { if (e.target === this.scroll || e.target === this.canvas || e.target === this.svg) this.select(null); });
    this.scroll.addEventListener('keydown', (e) => {
      if (e.key === 'Delete') { e.preventDefault(); this.removeSelected(); }
    });
    this.scroll.addEventListener('wheel', (e) => {
      if (!e.ctrlKey) return;
      e.preventDefault();
      this.setZoom(this.zoom * (e.deltaY < 0 ? 1.1 : 1 / 1.1));
    }, { passive: false });
    this.load();
  }

  get title() { return (this.name || t.dgNewTitle) + (this.dirty ? ' *' : '') + ` - ${this.serverName}.${this.db}`; }
  get label() { return `${t.dgDiagram} · ${this.db}`; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  // focus is called each time the tab comes to the front.
  focus() {
    this.onSeen?.();
    this.scroll.focus({ preventScroll: true });
  }

  // seen waits until the tab is in front: in one that is hidden the tables
  // have no size, and all would land in one place.
  async seen() {
    while (!this.scroll.clientWidth) await new Promise((r) => { this.onSeen = r; });
  }
  execute() {}
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() { this.closeMenu(); }

  setStatus(text, kind = '') { this.status = { text, kind }; this.onChange(this, 'status'); }
  setDirty(d = true) { this.dirty = d; this.onChange(this, 'title'); }

  buildToolbar() {
    const b = (text, title, fn) => h('button', { text, title, onclick: fn });
    this.viewSel = h('select', { title: t.dgTableView, onchange: () => { this.view = this.viewSel.value; this.renderAll(); this.spread(); this.setDirty(); } },
      VIEWS.map((v) => h('option', { value: v, text: t.dgViews[v] })));
    this.viewSel.value = this.view;
    this.zoomBtn = b('100%', t.zoomReset, () => this.setZoom(1));
    this.bar = h('div', { class: 'dg-bar' },
      b(t.dgAddTable, t.dgAddTable, () => this.addTableDialog()),
      b(t.dgAddRelated, t.dgAddRelatedTitle, () => this.addRelated()),
      b(t.dgRemove, t.dgRemoveTitle, () => this.removeSelected()),
      b(t.dgArrange, t.dgArrange, () => { this.arrange([...this.tables.values()]); this.setDirty(); }),
      this.viewSel,
      h('span', { class: 'sep' }),
      b('−', t.zoomOut, () => this.setZoom(this.zoom / 1.25)), this.zoomBtn, b('+', t.zoomIn, () => this.setZoom(this.zoom * 1.25)),
      h('span', { class: 'sep' }),
      b(t.dgSave, t.dgSaveTitle, () => this.save()),
      b(t.dgSaveAs, t.dgSaveAs, () => this.save(true)),
      b(t.dgExportSvg, t.dgExportSvg, () => this.export('svg')),
      b(t.dgExportPng, t.dgExportPng, () => this.export('png')));
  }

  // ---- loading ----
  async load() {
    try {
      if (!this.diagramId) {
        this.loaded = true;
        this.setStatus(t.dgReady);
        this.addTableDialog();
        return;
      }
      const d = await this.call('diagram.load', { id: this.diagramId });
      this.name = d.name;
      this.onChange(this, 'title'); // in a hidden tab the rest waits
      let def = {};
      try { def = JSON.parse(d.definition || '{}'); } catch { /* an unreadable definition opens empty */ }
      if (VIEWS.includes(def.view)) { this.view = def.view; this.viewSel.value = def.view; }
      const pos = new Map((def.tables || []).map((x) => [tkey(x), x]));
      await this.addTables((def.tables || []).map((x) => ({ schema: x.schema, name: x.name })), pos);
      this.loaded = true;
      this.setDirty(false);
      this.setStatus(t.dgReady);
    } catch (e) {
      this.setStatus(e.message, 'error');
      this.showNotice(e.message, true);
    }
  }

  showNotice(text, error = false) {
    this.notice.textContent = text;
    this.notice.classList.toggle('error', error);
    this.notice.hidden = !text;
  }

  // addTables fetches the model of the diagram's tables plus names and
  // draws it; pos gives saved positions, otherwise new tables are placed.
  // One at a time: each starts from the tables the one before has added.
  addTables(names, pos = null) {
    const add = this.adding.then(() => this.addNow(names, pos));
    this.adding = add.catch(() => {}); // the caller tells of it
    return add;
  }

  async addNow(names, pos) {
    const all = [...this.tables.values()].map((x) => ({ schema: x.data.schema, name: x.data.name }));
    const fresh = names.filter((n) => !this.tables.has(tkey(n)));
    if (!fresh.length && pos === null) return;
    const m = await this.call('diagram.model', { tables: [...all, ...fresh] });
    await this.seen();
    if (m.missing?.length) this.showNotice(t.dgMissing(m.missing.map(tkey)));
    const added = [];
    for (const d of m.tables) {
      const k = tkey(d);
      const old = this.tables.get(k);
      if (old) { old.data = d; continue; }
      const item = { data: d, x: 0, y: 0, w: 0, h: 0, el: null };
      const p = pos?.get(k);
      if (p) { item.x = p.x; item.y = p.y; item.placed = true; }
      this.tables.set(k, item);
      added.push(item);
    }
    this.relations = m.relations;
    this.renderAll();
    const unplaced = added.filter((x) => !x.placed);
    if (unplaced.length) {
      if (unplaced.length === this.tables.size) this.arrange(unplaced);
      else this.placeRight(unplaced);
    }
    this.drawLines();
    if (added.length) this.setDirty();
  }

  // ---- rendering ----
  renderAll() {
    for (const item of this.tables.values()) this.renderTable(item);
    this.drawLines();
  }

  renderTable(item) {
    const d = item.data;
    const rel = new Set(this.relations.flatMap((r) => [
      ...(tkey(r.from) === tkey(d) ? r.fromColumns : []), ...(tkey(r.to) === tkey(d) ? r.toColumns : [])]));
    const head = h('div', { class: 'dg-head', text: `${d.schema}.${d.name}`, title: `${d.schema}.${d.name}` });
    const body = h('div', { class: 'dg-cols' });
    if (this.view !== 'name') {
      for (const c of d.columns) {
        if (this.view === 'keys' && !c.pk && !c.fk) continue;
        const key = h('span', { class: 'dg-key' + (c.pk ? ' pk' : c.fk ? ' fk' : ''), text: c.pk ? '◆' : c.fk ? '◇' : '' });
        const row = h('div', { class: 'dg-col' + (rel.has(c.name) ? ' rel' : '') }, key, h('span', { class: 'dg-cname', text: c.name }));
        if (this.view === 'standard') {
          row.append(h('span', { class: 'dg-ctype', text: c.type }), h('span', { class: 'dg-cnull', text: c.nullable ? 'null' : '' }));
        }
        row.title = `${c.name} (${c.pk ? 'PK, ' : ''}${c.fk ? 'FK, ' : ''}${c.type}, ${c.nullable ? 'null' : 'not null'}${c.identity ? ', identity' : ''})`;
        body.append(row);
      }
    }
    const el = h('div', { class: 'dg-table' + (this.selected.has(item) ? ' selected' : ''), tabindex: '-1' }, head, body);
    el.style.left = item.x + 'px';
    el.style.top = item.y + 'px';
    if (item.el) item.el.replaceWith(el); else this.canvas.append(el);
    item.el = el;
    item.w = el.offsetWidth;
    item.h = el.offsetHeight;
    el.addEventListener('pointerdown', (e) => this.onPointerDown(e, item));
    el.addEventListener('contextmenu', (e) => { e.preventDefault(); this.select(item); this.menu(item, e.clientX, e.clientY); });
  }

  onPointerDown(e, item) {
    if (e.button !== 0) return;
    if (e.ctrlKey || e.metaKey) { this.toggleSelect(item); return; }
    if (!this.selected.has(item)) this.select(item);
    e.preventDefault();
    this.scroll.focus({ preventScroll: true });
    const moving = [...this.selected].map((x) => ({ x, x0: x.x, y0: x.y }));
    const sx = e.clientX, sy = e.clientY;
    let moved = false;
    const move = (ev) => {
      const dx = (ev.clientX - sx) / this.zoom, dy = (ev.clientY - sy) / this.zoom;
      if (!moved && Math.abs(dx) + Math.abs(dy) < 3) return;
      moved = true;
      for (const m of moving) {
        m.x.x = Math.max(0, Math.round(m.x0 + dx));
        m.x.y = Math.max(0, Math.round(m.y0 + dy));
        m.x.el.style.left = m.x.x + 'px';
        m.x.el.style.top = m.x.y + 'px';
      }
      this.drawLines();
    };
    const up = () => {
      document.removeEventListener('pointermove', move);
      document.removeEventListener('pointerup', up);
      if (moved) this.setDirty();
    };
    document.addEventListener('pointermove', move);
    document.addEventListener('pointerup', up);
  }

  select(item) {
    for (const s of this.selected) s.el?.classList.remove('selected');
    this.selected.clear();
    if (item) { this.selected.add(item); item.el.classList.add('selected'); }
  }

  toggleSelect(item) {
    if (this.selected.has(item)) { this.selected.delete(item); item.el.classList.remove('selected'); }
    else { this.selected.add(item); item.el.classList.add('selected'); }
  }

  // ---- layout ----
  // arrange puts tables in columns by foreign key depth: a table that
  // references nothing is left, the tables that reference it to its right.
  arrange(items) {
    const byKey = new Map(items.map((x) => [tkey(x.data), x]));
    const refs = new Map(items.map((x) => [x, []]));
    for (const r of this.relations) {
      const a = byKey.get(tkey(r.from)), b = byKey.get(tkey(r.to));
      if (a && b && a !== b) refs.get(a).push(b);
    }
    const level = new Map();
    const depth = (x, seen) => {
      if (level.has(x)) return level.get(x);
      if (seen.has(x)) return 0;
      seen.add(x);
      const l = refs.get(x).length ? 1 + Math.max(...refs.get(x).map((y) => depth(y, seen))) : 0;
      seen.delete(x);
      level.set(x, l);
      return l;
    };
    items.forEach((x) => depth(x, new Set()));
    const cols = [];
    for (const x of items) (cols[level.get(x)] ||= []).push(x);
    const perCol = Math.max(4, Math.ceil(Math.sqrt(items.length)));
    let x0 = 20;
    for (const col of cols.filter(Boolean)) {
      col.sort((a, b) => tkey(a.data).localeCompare(tkey(b.data)));
      for (let i = 0; i < col.length; i += perCol) {
        const part = col.slice(i, i + perCol);
        let y = 20;
        const w = Math.max(...part.map((p) => p.w));
        for (const p of part) { this.move(p, x0, y); y += p.h + 36; }
        x0 += w + 90;
      }
    }
    this.drawLines();
  }

  // placeRight puts new tables in a column right of the diagram.
  placeRight(items) {
    const placed = [...this.tables.values()].filter((x) => !items.includes(x));
    let x0 = placed.length ? Math.max(...placed.map((p) => p.x + p.w)) + 90 : 20;
    let y = 20;
    for (const p of items) {
      this.move(p, x0, y);
      y += p.h + 36;
      if (y > 1600) { y = 20; x0 += Math.max(...items.map((q) => q.w)) + 90; }
    }
  }

  // spread moves tables right or down where they now overlap (a wider
  // table view), keeping the layout's order.
  spread() {
    const items = [...this.tables.values()];
    const gap = 40;
    for (let pass = 0; pass < items.length; pass++) {
      let moved = false;
      items.sort((a, b) => a.x - b.x || a.y - b.y);
      for (let i = 0; i < items.length; i++) {
        for (let j = 0; j < i; j++) {
          const a = items[j], b = items[i];
          const overlapY = a.y < b.y + b.h + gap / 2 && b.y < a.y + a.h + gap / 2;
          if (overlapY && b.x < a.x + a.w + gap && b.x + b.w > a.x) {
            const dx = a.x + a.w + gap - b.x;
            // Move everything from b's column on, so columns stay columns.
            for (const c of items) if (c.x >= b.x && c !== a) this.move(c, c.x + dx, c.y);
            moved = true;
          }
        }
      }
      if (!moved) break;
    }
    this.drawLines();
  }

  move(item, x, y) {
    item.x = x;
    item.y = y;
    item.el.style.left = x + 'px';
    item.el.style.top = y + 'px';
  }

  setZoom(z) {
    this.zoom = Math.min(2, Math.max(0.2, z));
    this.canvas.style.zoom = this.zoom;
    this.zoomBtn.textContent = Math.round(this.zoom * 100) + '%';
  }

  // ---- relationship lines ----
  // routes computes an orthogonal line for each foreign key, from the
  // referencing table (∞ end) to the referenced one (key end). Lines that
  // meet the same side of a table are spread along it.
  routes() {
    const out = [];
    const ends = new Map(); // "table|side" → [{route, which, along}]
    const sideOf = (a, b) => {
      if (a.x + a.w + 30 < b.x) return ['right', 'left'];
      if (b.x + b.w + 30 < a.x) return ['left', 'right'];
      return a.y < b.y ? ['bottom', 'top'] : ['top', 'bottom'];
    };
    for (const r of this.relations) {
      const a = this.tables.get(tkey(r.from)), b = this.tables.get(tkey(r.to));
      if (!a || !b) continue;
      const route = { r, a, b, self: a === b };
      out.push(route);
      if (route.self) continue;
      const [sa, sb] = sideOf(a, b);
      route.sa = sa;
      route.sb = sb;
      for (const [item, side, other, which] of [[a, sa, b, 'a'], [b, sb, a, 'b']]) {
        const k = tkey(item.data) + '|' + side;
        const horiz = side === 'left' || side === 'right';
        if (!ends.has(k)) ends.set(k, []);
        ends.get(k).push({ route, which, along: horiz ? other.y + other.h / 2 : other.x + other.w / 2 });
      }
    }
    for (const [k, list] of ends) {
      const side = k.split('|')[1];
      list.sort((p, q) => p.along - q.along);
      list.forEach((e, i) => {
        const it = e.which === 'a' ? e.route.a : e.route.b;
        const f = (i + 1) / (list.length + 1);
        let pt;
        if (side === 'left') pt = [it.x, it.y + Math.min(it.h - 10, Math.max(14, it.h * f))];
        else if (side === 'right') pt = [it.x + it.w, it.y + Math.min(it.h - 10, Math.max(14, it.h * f))];
        else if (side === 'top') pt = [it.x + it.w * f, it.y];
        else pt = [it.x + it.w * f, it.y + it.h];
        e.route[e.which === 'a' ? 'pa' : 'pb'] = pt;
      });
    }
    for (const rt of out) {
      if (rt.self) {
        const { a } = rt;
        const x = a.x + a.w, y = a.y + 12;
        rt.d = `M${x},${y + 14} h24 v-26 h-${a.w / 2 + 24} v12`;
        rt.pa = [x, y + 14];
        rt.pb = [x - a.w / 2, y - 0];
        rt.sa = 'right';
        rt.sb = 'top';
        continue;
      }
      const [x1, y1] = rt.pa, [x2, y2] = rt.pb;
      if (rt.sa === 'left' || rt.sa === 'right') {
        const mx = Math.round((x1 + x2) / 2);
        rt.d = `M${x1},${y1} H${mx} V${y2} H${x2}`;
      } else {
        const my = Math.round((y1 + y2) / 2);
        rt.d = `M${x1},${y1} V${my} H${x2} V${y2}`;
      }
    }
    return out;
  }

  drawLines() {
    const rts = this.routes();
    this.svg.replaceChildren();
    let w = 400, hgt = 300;
    for (const it of this.tables.values()) { w = Math.max(w, it.x + it.w + 80); hgt = Math.max(hgt, it.y + it.h + 80); }
    this.canvas.style.width = w + 'px';
    this.canvas.style.height = hgt + 'px';
    this.svg.setAttribute('width', w);
    this.svg.setAttribute('height', hgt);
    for (const rt of rts) this.svg.append(lineGroup(rt));
  }

  // ---- table operations ----
  async addTableDialog() {
    let names;
    try { names = await this.call('diagram.tables', {}); } catch (e) { this.showNotice(e.message, true); return; }
    const have = new Set(this.tables.keys());
    const filter = h('input', { class: 'dg-filter', placeholder: t.dgFilter, spellcheck: 'false' });
    const list = h('select', { class: 'dg-list', multiple: true, size: '16' },
      names.map((n) => h('option', { value: tkey(n), text: tkey(n), disabled: have.has(tkey(n)) })));
    filter.addEventListener('input', () => {
      const q = filter.value.toLowerCase();
      for (const o of list.options) o.hidden = !o.value.toLowerCase().includes(q);
    });
    const dlg = h('dialog', { class: 'connect-dialog dg-dialog' },
      h('div', { class: 'dialog-title', text: t.dgAddTable }),
      h('div', { class: 'dg-dialog-body' }, filter, list, h('small', { text: t.dgAddHint })));
    const close = () => { dlg.close(); dlg.remove(); };
    const add = async () => {
      const picked = [...list.selectedOptions].map((o) => names.find((n) => tkey(n) === o.value));
      close();
      if (!picked.length) return;
      this.setStatus(t.dgLoading);
      try { await this.addTables(picked); this.setStatus(t.dgReady); } catch (e) { this.setStatus(e.message, 'error'); this.showNotice(e.message, true); }
    };
    list.addEventListener('dblclick', add);
    dlg.append(h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }),
      h('button', { class: 'primary', text: t.dgAdd, onclick: add }), h('button', { text: t.close, onclick: close })));
    onEscape(dlg, close);
    document.body.append(dlg);
    dlg.showModal();
    filter.focus();
  }

  async addRelated(item = null) {
    const items = item ? [item] : [...this.selected];
    if (!items.length) { this.showNotice(t.dgSelectFirst); return; }
    try {
      const lists = await Promise.all(items.map((x) => this.call('diagram.related', { table: { schema: x.data.schema, name: x.data.name } })));
      await this.addTables(lists.flat());
    } catch (e) { this.showNotice(e.message, true); }
  }

  removeSelected() {
    if (!this.selected.size) return;
    for (const it of this.selected) { it.el.remove(); this.tables.delete(tkey(it.data)); }
    this.selected.clear();
    const keep = new Set(this.tables.keys());
    this.relations = this.relations.filter((r) => keep.has(tkey(r.from)) && keep.has(tkey(r.to)));
    this.drawLines();
    this.setDirty();
  }

  menu(item, x, y) {
    this.closeMenu();
    const items = [[t.dgAddRelated, () => this.addRelated(item)], [t.dgRemove, () => this.removeSelected()],
      [t.copyName, () => copyText([item.data.schema, item.data.name].map((s) => `[${s.replaceAll(']', ']]')}]`).join('.'))]];
    this.menuEl = h('div', { class: 'menu', role: 'menu', style: { left: x + 'px', top: y + 'px' } },
      items.map(([label, fn]) => h('button', { role: 'menuitem', text: label, onclick: () => { this.closeMenu(); fn(); } })));
    const off = (e) => { if (!this.menuEl?.contains(e.target)) this.closeMenu(); };
    this.offMenu = off;
    document.addEventListener('pointerdown', off);
    this.menuEl.addEventListener('keydown', (e) => { if (e.key === 'Escape') this.closeMenu(); });
    document.body.append(this.menuEl);
    this.menuEl.querySelector('button').focus();
  }

  closeMenu() {
    this.menuEl?.remove();
    this.menuEl = null;
    if (this.offMenu) document.removeEventListener('pointerdown', this.offMenu);
  }

  // ---- saving ----
  definition() {
    return JSON.stringify({
      version: 1, view: this.view,
      tables: [...this.tables.values()].map((x) => ({ schema: x.data.schema, name: x.data.name, x: x.x, y: x.y })),
    });
  }

  async save(as = false) {
    // A part of a diagram must not replace the whole one.
    if (!this.loaded) { this.showNotice(t.dgNotLoaded, true); return; }
    let id = this.diagramId, name = this.name;
    if (as || !id) {
      const n = await ask(t.dgSaveName, name || 'Diagram_0');
      if (!n) return;
      if (as) id = 0;
      name = n;
    }
    const diagram = { id, name, definition: this.definition() };
    try {
      const r = await this.call('diagram.save', { diagram });
      this.done(r.id, name);
    } catch (e) {
      if (e.code !== 'nostore') { this.setStatus(e.message, 'error'); this.showNotice(e.message, true); return; }
      if (!(await scriptDialog({ title: t.dgStoreTitle, text: t.dgStoreText(this.db), script: e.data.script, env: envOf(this.profile), okText: t.dgStoreOk }))) return;
      try {
        await this.call('diagram.create-store', {});
        const r = await this.call('diagram.save', { diagram });
        this.done(r.id, name);
      } catch (e2) { this.setStatus(e2.message, 'error'); this.showNotice(e2.message, true); }
    }
  }

  done(id, name) {
    this.diagramId = id;
    this.name = name;
    this.setDirty(false);
    this.setStatus(t.dgSaved);
    this.showNotice('');
    this.onSaved(this);
  }

  // ---- export ----
  // svgText draws the diagram as a standalone SVG with fixed light colors.
  svgText() {
    const rts = this.routes();
    let w = 0, hgt = 0;
    for (const it of this.tables.values()) { w = Math.max(w, it.x + it.w + 20); hgt = Math.max(hgt, it.y + it.h + 20); }
    const esc = (s) => String(s).replace(/[&<>"]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
    const parts = [`<svg xmlns="${SVG}" width="${w}" height="${hgt}" viewBox="0 0 ${w} ${hgt}" font-family="Segoe UI, DejaVu Sans, sans-serif" font-size="12">`,
      `<rect width="100%" height="100%" fill="#ffffff"/>`];
    for (const rt of rts) {
      parts.push(`<path d="${rt.d}" fill="none" stroke="#555" stroke-width="1.2"${rt.r.disabled ? ' stroke-dasharray="5 4"' : ''}/>`);
      const [ix, iy] = endOffset(rt.pa, rt.sa, 10), [kx, ky] = endOffset(rt.pb, rt.sb, 10);
      parts.push(`<text x="${ix}" y="${iy + 4}" text-anchor="middle" font-size="14">∞</text>`);
      parts.push(`<text x="${kx}" y="${ky + 4}" text-anchor="middle" font-size="11" fill="#b8860b">◆</text>`);
    }
    for (const it of this.tables.values()) {
      const r = it.el.getBoundingClientRect(), z = this.zoom;
      parts.push(`<g transform="translate(${it.x},${it.y})"><rect width="${it.w}" height="${it.h}" fill="#fff" stroke="#8c959f"/>`);
      const head = it.el.querySelector('.dg-head');
      const hh = head.offsetHeight;
      parts.push(`<rect width="${it.w}" height="${hh}" fill="#dbe7f7" stroke="#8c959f"/><text x="6" y="${hh / 2 + 4}" font-weight="bold">${esc(head.textContent)}</text>`);
      for (const row of it.el.querySelectorAll('.dg-col')) {
        const rr = row.getBoundingClientRect();
        const y = (rr.top - r.top) / z + rr.height / z / 2 + 4;
        const key = row.querySelector('.dg-key').textContent;
        if (key) parts.push(`<text x="8" y="${y}" fill="#b8860b" font-size="10">${esc(key)}</text>`);
        parts.push(`<text x="22" y="${y}">${esc(row.querySelector('.dg-cname').textContent)}</text>`);
        const type = row.querySelector('.dg-ctype');
        if (type) parts.push(`<text x="${(type.getBoundingClientRect().left - r.left) / z}" y="${y}" fill="#656d76">${esc(type.textContent)}</text>`);
      }
      parts.push('</g>');
    }
    parts.push('</svg>');
    return { text: parts.join('\n'), w, h: hgt };
  }

  async export(kind) {
    if (!this.tables.size) return;
    const { text, w, h: hgt } = this.svgText();
    const base = (this.name || 'Diagram').replace(/[^\w.-]+/g, '_');
    if (kind === 'svg') { download(new Blob([text], { type: 'image/svg+xml' }), base + '.svg'); return; }
    const img = new Image();
    img.onload = () => {
      const c = document.createElement('canvas');
      const scale = pngScale(w, hgt);
      c.width = Math.floor(w * scale);
      c.height = Math.floor(hgt * scale);
      const g = c.getContext('2d');
      g.scale(scale, scale);
      g.drawImage(img, 0, 0);
      c.toBlob((b) => (b ? download(b, base + '.png') : this.showNotice(t.dgPngFailed, true)), 'image/png');
    };
    img.onerror = () => this.showNotice(t.dgPngFailed, true);
    img.src = 'data:image/svg+xml,' + encodeURIComponent(text); // the page's policy has no blob: pictures
  }
}

// pngScale is 2 for a sharp picture, less when the browser could not make one
// that big.
function pngScale(w, hgt) {
  const side = 32767, area = 16384 * 16384;
  return Math.min(2, side / w, side / hgt, Math.sqrt(area / (w * hgt)));
}

function endOffset([x, y], side, d) {
  if (side === 'left') return [x - d, y - 6];
  if (side === 'right') return [x + d, y - 6];
  if (side === 'top') return [x + 8, y - d + 2];
  return [x + 8, y + d + 4];
}

function lineGroup(rt) {
  const g = document.createElementNS(SVG, 'g');
  g.setAttribute('class', 'dg-rel' + (rt.r.disabled ? ' disabled' : ''));
  const title = document.createElementNS(SVG, 'title');
  title.textContent = `${rt.r.name}\n${rt.r.from.schema}.${rt.r.from.name} (${rt.r.fromColumns.join(', ')}) → ${rt.r.to.schema}.${rt.r.to.name} (${rt.r.toColumns.join(', ')})`;
  const path = document.createElementNS(SVG, 'path');
  path.setAttribute('d', rt.d);
  const hit = document.createElementNS(SVG, 'path');
  hit.setAttribute('d', rt.d);
  hit.setAttribute('class', 'dg-hit');
  const inf = document.createElementNS(SVG, 'text');
  const [ix, iy] = endOffset(rt.pa, rt.sa, 10);
  inf.setAttribute('x', ix);
  inf.setAttribute('y', iy + 4);
  inf.setAttribute('class', 'dg-inf');
  inf.textContent = '∞';
  const key = document.createElementNS(SVG, 'text');
  const [kx, ky] = endOffset(rt.pb, rt.sb, 10);
  key.setAttribute('x', kx);
  key.setAttribute('y', ky + 4);
  key.setAttribute('class', 'dg-pk');
  key.textContent = '◆';
  g.append(title, path, hit, inf, key);
  return g;
}

function download(blob, name) {
  const a = h('a', { href: URL.createObjectURL(blob), download: name });
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 10000);
}

// ask is a small prompt dialog; resolves with the text or null.
function ask(title, value) {
  return new Promise((resolve) => {
    const input = h('input', { class: 'dg-filter', value, spellcheck: 'false', maxlength: '128' });
    const dlg = h('dialog', { class: 'connect-dialog dg-dialog' }, h('div', { class: 'dialog-title', text: title }), h('div', { class: 'dg-dialog-body' }, input));
    const done = (v) => { dlg.close(); dlg.remove(); resolve(v); };
    const ok = () => { const v = input.value.trim(); if (v) done(v); };
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); ok(); } });
    dlg.append(h('div', { class: 'dialog-buttons' }, h('span', { class: 'spacer' }),
      h('button', { class: 'primary', text: t.ok, onclick: ok }), h('button', { text: t.cancel, onclick: () => done(null) })));
    onEscape(dlg, () => { done(null); });
    document.body.append(dlg);
    dlg.showModal();
    input.select();
  });
}
