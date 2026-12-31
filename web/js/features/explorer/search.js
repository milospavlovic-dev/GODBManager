import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';

const DELAY = 300; // ms after the last key

// Search finds objects by name, or by their source, on the server of the
// selected node. The hits take the place of the tree and have the same
// menus; Enter or a double-click shows the object in the tree.
export class Search {
  constructor(explorer) {
    this.oe = explorer;
    this.active = false;
    this.items = [];
    this.code = false;
    this.input = h('input', { type: 'search', placeholder: t.oeSearch, 'aria-label': t.oeSearch, title: t.oeSearchTitle, spellcheck: 'false' });
    this.btnCode = h('button', { class: 'toggle', text: t.oeSearchCode, title: t.oeSearchCodeTitle, 'aria-pressed': 'false', onclick: () => {
      this.code = !this.code;
      this.btnCode.setAttribute('aria-pressed', String(this.code));
      this.run();
      this.input.focus();
    } });
    this.scope = h('select', { 'aria-label': t.databaseName, onchange: () => { this.run(); this.input.focus(); } });
    this.bar = h('div', { class: 'oe-search', role: 'search', hidden: true }, this.input, this.btnCode, this.scope);
    this.note = h('div', { class: 'oe-found', role: 'status', hidden: true });
    this.list = h('ul', { class: 'tree oe-hits', role: 'tree', 'aria-label': t.oeSearch, tabindex: '0', hidden: true });
    explorer.tree.before(this.bar, this.note);
    explorer.tree.after(this.list);
    explorer.withMenu(this.list);
    this.list.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') { e.preventDefault(); this.input.focus(); }
      else if (e.key === 'ArrowUp' && explorer.selected === this.items[0]) { e.preventDefault(); this.input.focus(); }
      else explorer.onKey(e);
    });
    this.input.addEventListener('input', () => {
      clearTimeout(this.timer);
      if (!this.input.value.trim()) { this.close(); return; }
      this.timer = setTimeout(() => this.run(), DELAY);
    });
    this.input.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') { e.preventDefault(); this.input.value = ''; this.close(); }
      else if (e.key === 'Enter') { e.preventDefault(); clearTimeout(this.timer); this.run(true); }
      else if (e.key === 'ArrowDown' && this.items.length) { e.preventDefault(); explorer.select(this.items[0]); }
    });
  }

  // update follows the selected node: the search goes to its server, and
  // to its database unless the user takes all. The pane keeps its height:
  // the tree below must not move between two clicks.
  update() {
    if (this.active) return;
    const node = this.oe.selected;
    const server = node?.server || this.oe.servers.values().next().value;
    this.bar.hidden = !(server?.connected && server.caps?.features?.search);
    const db = node?.data.db || '';
    if (this.server === server && this.db === db) return;
    this.server = server;
    this.db = db;
    this.scope.replaceChildren(...(db ? [h('option', { value: db, text: db })] : []), h('option', { value: '', text: t.oeAllDatabases }));
  }

  focus() {
    if (this.bar.hidden) return;
    this.input.focus();
    this.input.select();
  }

  // run searches once at a time: while one search is on its way, only the
  // last of the next ones is remembered.
  async run(again = false) {
    const text = this.input.value.trim();
    if (!text) return;
    const { server } = this;
    if (!server) return;
    const ask = { db: this.scope.value, text, source: this.code };
    const key = JSON.stringify(ask);
    if (!again && this.active && key === this.key) return;
    this.next = null;
    if (this.busy) { this.next = again; return; }
    this.busy = true;
    this.say(t.oeSearching);
    this.open();
    try {
      const r = await this.oe.call(server.profile, 'search', ask.db, { text, source: ask.source });
      // The box was emptied, or another search follows.
      if (this.active && this.next === null) { this.key = key; this.showHits(server, r, ask); }
    } catch (e) {
      if (this.active && this.next === null) { this.key = ''; this.fill([]); this.say(e.message, true); }
    } finally { this.busy = false; }
    if (this.next !== null && this.active) this.run(this.next);
  }

  open() {
    this.active = true;
    this.note.hidden = this.list.hidden = false;
    this.oe.tree.hidden = true;
  }

  close() {
    if (!this.active) return;
    this.active = false;
    this.next = null;
    this.key = '';
    this.note.hidden = this.list.hidden = true;
    this.oe.tree.hidden = false;
    if (this.oe.selected?.hit) this.oe.selected = null;
    this.fill([]);
    this.update();
  }

  say(text, bad = false) {
    this.note.textContent = text;
    this.note.classList.toggle('error', bad);
  }

  fill(items) {
    if (this.oe.selected?.hit) this.oe.selected = null;
    this.items = items;
    this.list.replaceChildren(...items.map((x) => x.li));
    this.list.scrollTop = 0;
  }

  showHits(server, r, ask) {
    const root = { level: 0, server };
    this.fill(r.hits.map((hit) => {
      const item = this.oe.item(hit.node, root);
      item.hit = hit;
      const where = [hit.column, hit.parent, hit.source, ask.db ? '' : hit.node.db].filter(Boolean).join(' · ');
      if (where) item.row.append(h('span', { class: 'where', text: where, title: where }));
      return item;
    }));
    this.say([t.oeFound(r.hits.length, r.more), r.failed && t.oeNotSearched(r.failed)].filter(Boolean).join('. '));
  }

  // show leaves the search and selects the object in the tree.
  async show(item) {
    const { path } = item.hit;
    if (!path) return;
    const { server } = item;
    this.input.value = '';
    this.close();
    if (!await this.oe.reveal(server, path)) this.oe.showError(this.oe.selected, t.oeNotFound);
  }
}
