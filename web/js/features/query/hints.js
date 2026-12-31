import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { startWorker, addClient, removeClient } from './worker.js';

// Hints shows the parameters of the call being written, above the line, and
// what the word under the mouse is (ADR-0008). Both only show: they never
// change the text or take the focus.

const DELAY = 350; // ms the mouse must rest on a word

let nextId = 0;

export class Hints {
  constructor(editor, source) {
    this.editor = editor;
    this.ta = editor.ta;
    this.source = source;
    this.key = addClient({ onAnswer: (m) => this[m.op]?.onAnswer(m) });
    this.signature = new Hint(this, 'signature');
    this.hover = new Hint(this, 'hover');
    this.signature.el.id = 'sig' + ++nextId;
    const on = (type, fn) => this.ta.addEventListener(type, fn);
    on('input', (e) => this.onInput(e));
    on('blur', () => this.close());
    on('scroll', () => { this.hover.close(); this.signature.place(); });
    on('pointerdown', () => this.stopHover());
    on('pointerleave', () => this.stopHover());
    on('pointermove', (e) => this.onMove(e));
    this.onSelection = () => { if (this.signature.wanted && document.activeElement === this.ta) this.ask(); };
    document.addEventListener('selectionchange', this.onSelection);
    editor.hints = this;
  }

  dispose() {
    this.close();
    document.removeEventListener('selectionchange', this.onSelection);
    removeClient(this.key);
    this.editor.hints = null;
  }

  close() {
    this.stopHover();
    this.signature.close();
  }

  // ---- parameters ----

  onInput(e) {
    this.stopHover();
    if (e.isComposing) return;
    const at = this.ta.selectionStart;
    const c = this.ta.value[at - 1];
    const opens = e.inputType === 'insertText' && (c === '(' || c === ',' ||
      c === ' ' && /\bexec(ute)?\s[^;]*$/i.test(this.ta.value.slice(Math.max(0, at - 1000), at)));
    if (opens || this.signature.wanted) this.ask();
  }

  ask() {
    const { selectionStart: pos, selectionEnd: end } = this.ta;
    if (pos !== end) return this.signature.close();
    if (this.signature.text === this.ta.value && this.signature.pos === pos) return; // selectionchange after input
    this.signature.ask(pos);
  }

  // onKey is called after the list of suggestions had its turn.
  onKey(e) {
    this.stopHover();
    if ((e.ctrlKey || e.metaKey) && e.shiftKey && !e.altKey && e.code === 'Space') { // SSMS: Parameter Info
      e.preventDefault();
      this.signature.close();
      this.ask();
      return true;
    }
    if (e.key === 'Escape' && this.signature.wanted) {
      e.preventDefault();
      this.signature.close();
      return true;
    }
    if (e.key === 'F5' || (e.ctrlKey && e.key.toLowerCase() === 'e')) this.signature.close();
    return false;
  }

  // ---- hover ----

  onMove(e) {
    if (e.pointerType === 'touch' || e.buttons) return this.stopHover();
    if (e.clientX === this.x && e.clientY === this.y) return;
    this.x = e.clientX; this.y = e.clientY;
    clearTimeout(this.timer);
    const r = this.hover.result;
    if (r) {
      const at = this.editor.offsetAt(this.x, this.y);
      if (at >= r.from && at < r.to) return;
      this.hover.close();
    }
    this.timer = setTimeout(() => {
      if (this.editor.assist?.items) return; // the list is in use
      const at = this.editor.offsetAt(this.x, this.y);
      if (at >= 0 && /[\p{L}\p{N}_@#$[\]" ]/u.test(this.ta.value[at])) this.hover.ask(at);
    }, DELAY);
  }

  stopHover() {
    clearTimeout(this.timer);
    this.hover.close();
  }
}

// Hint is one of the two boxes: it asks the worker, waits for names that
// are missing, and shows the answer.
class Hint {
  constructor(owner, op) {
    this.owner = owner;
    this.op = op;
    this.rev = 0;
    this.wanted = false; // asked for and not closed
    this.result = null;  // what is on the screen
    this.bottom = null;  // its lower edge, when it is below the line
    this.el = h('div', { class: 'hint ' + op, role: op === 'hover' ? 'tooltip' : 'status' });
  }

  ask(pos) {
    const src = this.owner.source();
    const w = src && startWorker();
    if (!w) return this.close();
    this.stop?.();
    this.wanted = true;
    this.src = src;
    this.pos = pos;
    this.text = this.owner.ta.value;
    w.postMessage({ op: this.op, key: this.owner.key, rev: ++this.rev, text: this.text, pos, server: src.names.profile, database: src.database || '' });
  }

  onAnswer(m) {
    if (m.rev !== this.rev || !this.wanted) return;
    const r = m.result;
    const { names, ask } = this.src;
    let wait = r && names.fulfil(ask, r.need) && Object.keys(r.need).length > 0;
    if (r?.object && !wait) wait = names.freshen(ask, r.object);
    if (wait) this.stop = this.again(names);
    if (r && (r.name || r.title)) return this.show(r);
    if (wait) return this.hide();
    this.close();
  }

  // again asks once more when the names arrive.
  again(names) {
    const rev = this.rev;
    const stop = names.watch(() => { stop(); this.stop = null; if (rev === this.rev) this.ask(this.pos); });
    return () => { stop(); this.stop = null; };
  }

  show(r) {
    this.result = r;
    this.el.replaceChildren(...(this.op === 'hover' ? hoverBody(r) : signatureBody(r)));
    if (!this.el.isConnected) document.body.append(this.el);
    if (this.op === 'signature') this.owner.ta.setAttribute('aria-describedby', this.el.id);
    this.place();
  }

  place() {
    if (!this.result) return;
    const { editor, ta } = this.owner;
    const caret = editor.caretPoint(this.op === 'hover' ? this.result.from : ta.selectionStart);
    if (caret.bottom < caret.box.top || caret.top > caret.box.bottom) return this.hide();
    const { offsetWidth: w, offsetHeight: hh } = this.el;
    let x = caret.x, top;
    if (this.op === 'hover') {
      top = caret.bottom + hh + 4 <= innerHeight || caret.top - hh < 4 ? caret.bottom + 3 : caret.top - hh - 3;
    } else {
      // Above the line, under the beginning of the name; below only when
      // the list of suggestions is above.
      const { from } = this.result;
      if (!ta.value.slice(from, ta.selectionStart).includes('\n')) x = editor.caretPoint(from).x;
      const list = editor.assist?.items && editor.assist.el.getBoundingClientRect();
      const below = caret.top - hh - 3 < 0 || (list && list.top < caret.top);
      top = below ? caret.bottom + 3 : caret.top - hh - 3;
    }
    this.el.style.left = Math.max(4, Math.min(x, innerWidth - w - 4)) + 'px';
    this.el.style.top = top + 'px';
    if (this.op === 'signature') this.moveList(top > caret.top ? top + hh : null);
  }

  // moveList puts the list of suggestions under a hint below the line.
  moveList(bottom) {
    if (this.bottom === bottom) return;
    this.bottom = bottom;
    const { assist } = this.owner.editor;
    if (assist?.items) assist.place();
  }

  hide() {
    this.result = null;
    this.el.remove();
    if (this.op !== 'signature') return;
    this.owner.ta.removeAttribute('aria-describedby');
    this.moveList(null);
  }

  close() {
    this.wanted = false;
    this.rev++;
    this.text = null;
    this.stop?.();
    this.hide();
  }
}

const code = (text, cls = '') => h('span', { class: cls, text });

function callText(params, active, returns, exec) {
  const list = [];
  (params || []).forEach((p, i) => { if (i) list.push(', '); list.push(code(p, i === active ? 'on' : '')); });
  if (!list.length && exec) list.push(code(t.hintNoParams, 'dim'));
  return [exec ? ' ' : '(', ...list, exec ? '' : ')', returns ? code(' → ' + returns, 'dim') : ''];
}

function signatureBody(r) {
  return [h('code', {}, code(r.name), ...callText(r.params, r.active, r.returns, r.exec)), note(r.note)].filter(Boolean);
}

function note(text) { return text ? h('div', { class: 'note', text }) : null; }

function hoverBody(r) {
  const about = [t.acKinds[r.kind], r.alias && t.hintAlias(r.alias), r.of && t.hintOf(r.kind, r.of), r.rows != null && t.hintRows(r.rows)].filter(Boolean).join(' · ');
  const title = r.call ? [code(r.title), ...callText(r.params, -1, r.returns, r.kind === 'procedure' || r.kind === 'synonym')]
    : [code(r.title), r.detail ? code('  ' + r.detail, 'dim') : ''];
  const cols = (r.columns || []).flatMap((c) => [code(c.name), code(c.detail || '', 'dim')]);
  return [
    h('code', {}, ...title),
    h('div', { class: 'dim', text: about }),
    cols.length ? h('div', { class: 'cols' }, ...cols) : null,
    r.more ? h('div', { class: 'dim', text: t.hintMore(r.more) }) : null,
    note(r.note),
  ].filter(Boolean);
}
