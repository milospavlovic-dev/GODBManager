import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { startWorker, addClient, removeClient } from './worker.js';

// Completion is the IntelliSense list of one editor (ADR-0008). It opens
// while typing, after a dot, and on Ctrl+Space. Only Tab, Enter and a click
// take a suggestion, so nothing the user types is ever changed unasked.

const ICONS = {
  keyword: 'k', type: 't', function: 'ƒ', database: '⛁', schema: '{}', table: '▦', view: '◫', synonym: '↷',
  tablefunction: 'ƒ', scalarfunction: 'ƒ', procedure: '▷', column: '▪', alias: 'a', join: '⋈', fill: '≡', variable: '@', temptable: '▦', cte: '▤', parameter: '@',
};
const PAGE = 10;
const wordChar = /[\p{L}\p{N}_@#$]/u;
let nextId = 0;

export class Completion {
  // source() gives { names, ask, database } of a connected tab, or null.
  constructor(editor, source) {
    this.editor = editor;
    this.ta = editor.ta;
    this.source = source;
    this.rev = 0;
    this.shown = 0;       // rev of the list on the screen
    this.items = null;    // null: closed
    this.dismissed = -1;  // start of the word where Escape closed the list
    this.id = 'ac' + ++nextId;
    this.key = addClient({ onAnswer: (m) => this.onAnswer(m) });
    this.el = h('div', { class: 'ac', role: 'listbox', id: this.id, 'aria-label': t.suggestions });
    this.list = h('div', { class: 'ac-list' });
    this.foot = h('div', { class: 'ac-foot' });
    this.el.append(this.list, this.foot);
    this.el.addEventListener('pointerdown', (e) => e.preventDefault()); // keep the focus in the editor
    this.list.addEventListener('click', (e) => {
      const row = e.target.closest('.ac-item');
      if (row) this.accept(this.items[+row.dataset.i]);
    });
    this.ta.addEventListener('input', (e) => this.onInput(e));
    this.ta.addEventListener('blur', () => { this.held = null; this.close(); });
    this.ta.addEventListener('pointerdown', () => this.close());
    this.ta.addEventListener('scroll', () => { if (this.items) this.place(); });
    editor.assist = this;
  }

  dispose() {
    this.close();
    removeClient(this.key);
    this.editor.assist = null;
  }

  onInput(e) {
    if (this.taking || this.editor.raising || e.isComposing) return;
    if (e.inputType === 'insertText' && e.data?.length === 1) {
      const c = e.data;
      if (wordChar.test(c)) return this.ask('type');
      if (c === '.' || c === '[' || c === '"') { this.dismissed = -1; return this.ask('type'); }
      this.dismissed = -1;
      if (c === '*') return this.ask('star');
      if (c === ' ' || c === '(') return this.ask('space');
      return this.close();
    }
    if (e.inputType?.startsWith('delete')) {
      // The word where Escape was pressed is gone: a new one may open again.
      if (this.ta.selectionStart <= this.dismissed) this.dismissed = -1;
      if (this.items) return this.ask(this.why);
    }
    this.close();
  }

  // ask requests the list for the caret. why: 'type', 'space' (open only
  // where a name must follow), 'star' (only for SELECT *) or 'key' (the user
  // asked for it).
  // again keeps the list on the screen until the new one comes.
  ask(why, again = false) {
    const src = this.source();
    const { selectionStart: pos, selectionEnd: end, value: text } = this.ta;
    const w = src && startWorker();
    if (!w || pos !== end) return this.close();
    if (why !== 'type' && !again) this.hide();
    this.why = why;
    this.waiting = null;
    this.asked = { rev: ++this.rev, pos, names: src.names, ask: src.ask };
    w.postMessage({ op: 'complete', key: this.key, rev: this.rev, text, pos, server: src.names.profile, database: src.database || '' });
  }

  onAnswer(m) {
    if (m.rev !== this.rev || !this.asked) return; // older than the last key
    this.answer(m.result);
    this.release();
  }

  answer(r) {
    const { names, ask, pos } = this.asked;
    if (!r || this.ta.selectionStart !== pos || document.activeElement !== this.ta) return this.close();
    const items = r.items || [];
    const typed = this.ta.value.slice(r.from, pos);
    const manual = this.why === 'key';
    if (names.fulfil(ask, r.need)) this.waitFor(names); // ask again when it arrives
    if (!manual && r.from === this.dismissed) return this.hide();
    if (this.why === 'space' && !r.open) return this.close();
    if (this.why === 'star' && items[0]?.kind !== 'fill' && !(this.waiting && !items.length)) return this.close();
    if (!items.length) {
      if (manual) return this.show([], r, this.waiting ? t.acLoading : t.acNothing);
      return this.hide();
    }
    // The one thing left is what is already written.
    if (items.length === 1 && items[0].insert.toLowerCase() === typed.toLowerCase()) return this.hide();
    if (manual && items.length === 1 && typed && !this.waiting) return this.accept(items[0], r);
    this.show(items, r, r.more ? t.acMore(items.length) : this.waiting ? t.acLoading : '');
  }

  waitFor(names) {
    const why = this.why, rev = this.rev;
    this.waiting?.();
    const stop = names.watch(() => {
      if (this.waiting !== cancel) return;
      cancel();
      if (rev === this.rev) this.ask(why, true);
    });
    const cancel = () => { stop(); if (this.waiting === cancel) this.waiting = null; };
    this.waiting = cancel;
  }

  show(items, r, note) {
    const keep = this.items && this.moved ? this.items[this.sel]?.label : null;
    this.items = items;
    this.from = r.from;
    this.to = r.to;
    this.shown = this.rev;
    // Nothing is chosen by Enter where a new name may be written, or before
    // the user typed or asked for something.
    this.soft = this.why !== 'key' && (r.soft || r.from === this.ta.selectionStart);
    this.sel = 0;
    if (keep) { const i = items.findIndex((x) => x.label === keep); if (i >= 0) this.sel = i; else this.moved = false; }
    this.list.replaceChildren(...items.map((x, i) => h('div', { class: 'ac-item', role: 'option', id: `${this.id}-${i}`, 'data-i': i },
      h('span', { class: 'ac-ic ac-' + x.kind, 'aria-hidden': 'true', text: ICONS[x.kind] || '' }),
      h('span', { class: 'ac-label', text: x.label }),
      h('span', { class: 'ac-detail', text: x.detail || t.acKinds[x.kind] || '' }))));
    this.foot.textContent = note;
    this.foot.hidden = !note;
    if (!this.el.isConnected) document.body.append(this.el);
    this.ta.setAttribute('aria-controls', this.id);
    this.place();
    this.editor.hints?.signature.place(); // the two make room for each other
    this.mark();
  }

  mark() {
    this.list.querySelector('[aria-selected]')?.removeAttribute('aria-selected');
    const row = this.list.children[this.sel];
    this.el.classList.toggle('soft', this.soft && !this.moved);
    if (!row) return;
    row.setAttribute('aria-selected', 'true');
    this.ta.setAttribute('aria-activedescendant', row.id);
    const top = row.offsetTop, bottom = top + row.offsetHeight;
    if (top < this.list.scrollTop) this.list.scrollTop = top;
    else if (bottom > this.list.scrollTop + this.list.clientHeight) this.list.scrollTop = bottom - this.list.clientHeight;
  }

  place() {
    const p = this.editor.caretPoint(this.from);
    if (p.bottom < p.box.top || p.top > p.box.bottom) return this.close();
    const { offsetWidth: w, offsetHeight: hh } = this.el;
    this.el.style.left = Math.max(4, Math.min(p.x - 26, innerWidth - w - 4)) + 'px';
    const bottom = this.editor.hints?.signature.bottom ?? p.bottom; // under a hint that is below the line
    this.el.style.top = (bottom + hh + 4 <= innerHeight || p.top - hh < 4 ? bottom + 2 : p.top - hh - 2) + 'px';
  }

  // hide closes the list; an answer on its way may open it again.
  hide() {
    if (!this.items) return;
    this.items = null;
    this.moved = false;
    this.el.remove();
    this.ta.removeAttribute('aria-activedescendant');
    this.ta.removeAttribute('aria-controls');
  }

  // close hides the list and drops the answers on their way.
  close() {
    this.rev++;
    this.asked = null;
    this.waiting?.();
    this.hide();
  }

  // onKey handles a key before the editor; true means it is done.
  onKey(e) {
    if (!['Shift', 'Control', 'Alt', 'Meta', 'AltGraph'].includes(e.key)) this.release(); // the next key must not overtake it
    const ctrl = e.ctrlKey || e.metaKey;
    if (ctrl && !e.altKey && !e.shiftKey && (e.code === 'Space' || e.key.toLowerCase() === 'j')) { // SSMS: Complete Word, List Members
      e.preventDefault();
      this.dismissed = -1;
      this.ask('key');
      return true;
    }
    if (!this.items) {
      // An answer on its way must not open a list after the caret moved on.
      if (!['Shift', 'Control', 'Alt', 'Meta', 'AltGraph'].includes(e.key) && e.key.length > 1 && !e.key.startsWith('Backspace')) this.close();
      return false;
    }
    if (['Shift', 'Control', 'Alt', 'Meta', 'AltGraph'].includes(e.key)) return false;
    if (ctrl || e.altKey || /^F\d/.test(e.key)) { if (e.key.length > 1 || !e.getModifierState('AltGraph')) this.close(); return false; }
    const n = this.items.length;
    const move = { ArrowDown: 1, ArrowUp: -1, PageDown: PAGE, PageUp: -PAGE }[e.key];
    if (move && !e.shiftKey && n) {
      e.preventDefault();
      // The first Down on an unchosen list chooses its first item.
      if (this.soft && !this.moved && move === 1) this.sel = 0;
      else if (Math.abs(move) === 1) this.sel = (this.sel + move + n) % n;
      else this.sel = Math.max(0, Math.min(n - 1, this.sel + move));
      this.moved = true;
      this.mark();
      return true;
    }
    if (e.key === 'Escape') {
      e.preventDefault();
      const from = this.from;
      this.close();
      this.dismissed = from;
      return true;
    }
    if ((e.key === 'Enter' || e.key === 'Tab') && !e.shiftKey && n) {
      if (this.shown !== this.rev && this.asked) {
        // The list is older than the text: the key waits for the new one.
        e.preventDefault();
        this.held = e.key;
        return true;
      }
      if (this.takes(e.key)) {
        e.preventDefault();
        this.accept(this.items[this.sel]);
        return true;
      }
    }
    if (e.key.length > 1 && e.key !== 'Backspace' && e.key !== 'Delete') this.close();
    return false;
  }

  // takes reports whether Enter or Tab takes the chosen item. Enter does
  // not where a new name may be written, or when the word is complete.
  takes(key) {
    const x = this.items?.[this.sel];
    if (!x) return false;
    const typed = this.ta.value.slice(this.from, this.ta.selectionStart);
    return key === 'Tab' || ((!this.soft || this.moved) && x.insert.toLowerCase() !== typed.toLowerCase());
  }

  // release does what the key that waited for the list does.
  release() {
    const key = this.held;
    if (!key) return;
    this.held = null;
    if (this.items && this.shown === this.rev && this.takes(key)) return this.accept(this.items[this.sel]);
    this.close();
    const { selectionStart: a, selectionEnd: b } = this.ta;
    if (key === 'Enter') return this.editor.newLine();
    this.editor.replace(a, b, '    ');
    this.editor.raise(a);
  }

  accept(x, r = this) {
    const { from } = r;
    const to = Math.max(r.to, this.ta.selectionStart);
    this.close();
    this.taking = true;
    try {
      if (x.insert.includes('\n')) this.editor.replaceQuietly(from, to, x.insert);
      else this.editor.replace(from, to, x.insert);
    } finally { this.taking = false; }
    if (!x.back) return;
    const at = from + x.insert.length - x.back; // between the parentheses of VALUES
    this.ta.setSelectionRange(at, at);
    this.editor.hints?.ask();
  }
}
