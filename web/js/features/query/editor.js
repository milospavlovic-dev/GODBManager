import { h } from '../../core/dom.js';
import { startWorker, addClient, removeClient } from './worker.js';
import * as commands from './commands.js';

// Editor v1 (ADR-0004): a textarea with a line-number gutter and a colored
// copy of the text underneath it. The textarea's own text is transparent,
// so the user sees the colored layer while typing, selecting and scrolling
// in a plain textarea. The same interface (getValue, setValue,
// getSelection, revealLine) will stay when the custom editor replaces it.
//
// Colors come from the T-SQL lexer in WebAssembly, run in a shared Web
// Worker (worker.js). Without it the editor is plain text.

const MAX_COLORED = 4 << 20; // characters; beyond that, plain text
const OVERSCAN = 8; // lines painted above and below the visible ones

// moveRanges moves ranges (step numbers each, the first two are start and
// end) onto the edited text: those before the change stay, those after it
// move by the length difference, and the ones the edit touched are dropped
// until new ones come.
function moveRanges(old, text, ranges, step) {
  const max = Math.min(old.length, text.length);
  let p = 0;
  while (p < max && old.charCodeAt(p) === text.charCodeAt(p)) p++;
  let s = 0;
  while (s < max - p && old.charCodeAt(old.length - 1 - s) === text.charCodeAt(text.length - 1 - s)) s++;
  const oldTail = old.length - s;
  const delta = text.length - old.length;
  const out = [];
  for (let i = 0; i < ranges.length; i += step) {
    const a = ranges[i], b = ranges[i + 1];
    const by = b <= p ? 0 : a >= oldTail ? delta : null;
    if (by === null) continue;
    out.push(a + by, b + by);
    if (step > 2) out.push(ranges[i + 2]);
  }
  return Uint32Array.from(out);
}

// pieces gives the text between from and to, with the ranges in elements
// that make(i) creates.
function pieces(text, from, to, ranges, step, make) {
  let lo = 0, hi = ranges.length / step; // first range that ends after from
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (ranges[mid * step + 1] <= from) lo = mid + 1; else hi = mid;
  }
  const frag = document.createDocumentFragment();
  let pos = from;
  for (let i = lo * step; i < ranges.length && ranges[i] < to; i += step) {
    const a = Math.max(ranges[i], from), b = Math.min(ranges[i + 1], to);
    if (a > pos) frag.append(text.slice(pos, a));
    const el = make(i);
    el.textContent = text.slice(a, b);
    frag.append(el);
    pos = b;
  }
  if (pos < to) frag.append(text.slice(pos, to));
  return frag;
}

export class Editor {
  // readOnly is an editor to read only. color(text) gives the colors of
  // another language than T-SQL: Uint32Array triples like the worker's.
  constructor(parent, text = '', { readOnly = false, color } = {}) {
    this.readOnly = readOnly;
    this.color = color;
    this.gutter = h('div', { class: 'gutter', 'aria-hidden': 'true' });
    this.ta = h('textarea', { spellcheck: 'false', autocomplete: 'off', autocapitalize: 'off', 'aria-label': 'Query editor', wrap: 'off' });
    this.pre = h('pre');
    this.layer = h('div', { class: 'hl', 'aria-hidden': 'true' }, this.pre);
    this.markPre = h('pre'); // the matches of Find, under the colored text
    this.pairPre = h('pre', { class: 'pair' }); // the parentheses that belong together
    this.el = h('div', { class: 'editor' }, this.gutter, h('div', { class: 'code' },
      h('div', { class: 'marks', 'aria-hidden': 'true' }, this.pairPre, this.markPre), this.layer, this.ta));
    parent.append(this.el);

    this.assist = null; // IntelliSense (complete.js); sees the keys first
    this.hints = null;  // parameter hints and hover (hints.js)
    this.find = null;   // Find and Replace (find.js)
    this.marks = null;  // Uint32Array pairs for marksText
    this.marksText = '';
    this.pair = null;   // Uint32Array pairs, for the text as it is
    this.pairRev = 0;
    this.rev = 0;
    this.sent = new Map(); // rev -> text sent to the worker
    this.spans = null; // Uint32Array triples for spansText
    this.spansText = '';
    this.lineText = null;
    this.lineStarts = [0];
    this.frame = 0;

    this.ta.value = text;
    this.ta.readOnly = readOnly;
    this.ta.addEventListener('input', (e) => { this.changed(); this.wordEnded(e); });
    this.ta.addEventListener('scroll', () => {
      this.gutter.scrollTop = this.ta.scrollTop;
      this.schedulePaint();
    });
    this.ta.addEventListener('keydown', (e) => this.onKey(e));
    this.ta.addEventListener('blur', () => { this.chord = false; });
    new ResizeObserver(() => this.schedulePaint()).observe(this.ta);
    this.renderGutter();
    if (color !== undefined) {
      this.setColored(!!color);
      if (color) this.request();
    } else if (startWorker()) {
      this.key = addClient({ onAnswer: (m) => (m.op === 'upper' ? this.onUpper(m) : m.op === 'pair' ? this.onPair(m) : this.onSpans(m.rev, m.spans)), onFail: () => this.setColored(false) });
      this.setColored(true);
      this.request();
      this.onSelection = () => this.findPair();
      document.addEventListener('selectionchange', this.onSelection);
    }
  }

  getValue() { return this.ta.value; }
  setValue(v) { this.ta.value = v; this.changed(); }
  focus() { this.ta.focus(); }

  // dispose stops coloring; call it when the tab is closed.
  dispose() {
    removeClient(this.key);
    if (this.onSelection) document.removeEventListener('selectionchange', this.onSelection);
    clearTimeout(this.pairTimer);
    cancelAnimationFrame(this.frame);
  }

  // getSelection returns the selected text and the editor line it starts
  // on, or the whole text from line 1 when nothing is selected.
  getSelection() {
    const { selectionStart: s, selectionEnd: e, value } = this.ta;
    if (s === e) return { text: value, line: 1 };
    return { text: value.slice(s, e), line: value.slice(0, s).split('\n').length };
  }

  revealLine(line) {
    const lines = this.ta.value.split('\n');
    const n = Math.max(1, Math.min(line, lines.length));
    let off = 0;
    for (let i = 0; i < n - 1; i++) off += lines[i].length + 1;
    this.ta.focus();
    this.ta.setSelectionRange(off, off + lines[n - 1].length);
    this.ta.scrollTop = Math.max(0, (n - 3) * this.lineHeight());
  }

  // revealRange scrolls until a piece of text can be seen. The focus stays
  // where it is.
  revealRange(from, to) {
    const ta = this.ta;
    const a = this.caretPoint(from);
    const x = Math.max(a.x, this.caretPoint(to).x);
    const lh = a.bottom - a.top;
    const top = a.top - a.box.top, height = ta.clientHeight;
    if (top < lh || top + 2 * lh > height) ta.scrollTop += top - Math.max(0, (height - lh) / 3);
    const left = a.x - a.box.left, right = x - a.box.left, width = ta.clientWidth;
    if (left < 0 || right > width - 16) {
      const all = ta.scrollLeft + right; // from the start of the line
      ta.scrollLeft = all < width - 16 ? 0 : Math.min(ta.scrollLeft + left - 60, all - width / 2);
    }
    this.schedulePaint();
  }

  changed() {
    this.clearPair();
    this.renderGutter();
    if (this.colored) this.request();
    if (this.colored || this.marks) this.paint(); // at once, with the old colors moved along the edit
  }

  // setLanguage picks the coloring for the connection's query language;
  // the lexer knows T-SQL only, anything else stays plain text.
  setLanguage(id) {
    if (id === 'tsql' || !id) return;
    removeClient(this.key);
    this.setColored(false);
  }

  setColored(on) {
    this.colored = on;
    if (!on) {
      this.el.classList.remove('colored');
      this.pre.replaceChildren();
    }
  }

  request() {
    const text = this.ta.value;
    if (text.length > MAX_COLORED) {
      this.spans = null;
      return;
    }
    if (this.color) {
      this.spans = this.color(text);
      this.spansText = text;
      this.schedulePaint();
      return;
    }
    const w = startWorker();
    if (!w) return;
    this.sent.set(++this.rev, text);
    w.postMessage({ op: 'color', key: this.key, rev: this.rev, text });
  }

  onSpans(rev, spans) {
    const text = this.sent.get(rev);
    for (const r of this.sent.keys()) if (r <= rev) this.sent.delete(r);
    if (text === undefined) return;
    this.spans = spans;
    this.spansText = text;
    this.schedulePaint();
  }

  // ---- pairs: ( ), BEGIN and CASE with END ----

  // findPair marks the pair at the caret, a moment after it stopped there.
  findPair() {
    if (!this.colored || document.activeElement !== this.ta) return;
    const { selectionStart: at, selectionEnd: b } = this.ta;
    if (this.pair && at === this.pairAt && at === b) return;
    this.clearPair();
    if (at === b && this.nearPair(at)) this.pairTimer = setTimeout(() => this.askPair(''), 60);
  }

  nearPair(at) {
    const text = this.ta.value.slice(Math.max(0, at - 6), at + 6), i = Math.min(at, 6);
    if (/[()]/.test(text.slice(Math.max(0, i - 1), i + 1))) return true;
    return /^(begin|end|case)$/i.test(/\w*$/.exec(text.slice(0, i))[0] + /^\w*/.exec(text.slice(i))[0]);
  }

  // askPair: then is '' to mark the pair, 'go' to go to its other end or
  // 'select' to select all of it.
  askPair(then) {
    clearTimeout(this.pairTimer);
    const text = this.ta.value;
    const w = this.colored && text.length <= MAX_COLORED && startWorker();
    if (!w) return;
    this.pairAt = this.ta.selectionStart;
    this.pairThen = then;
    w.postMessage({ op: 'pair', key: this.key, rev: ++this.pairRev, text, pos: this.pairAt });
  }

  onPair({ rev, pair }) {
    if (rev !== this.pairRev || this.ta.selectionStart !== this.pairAt) return;
    if (!pair) return;
    if (this.pairThen && pair.length === 4) {
      const [a, b, c, d] = pair;
      if (this.pairThen === 'select') this.ta.setSelectionRange(Math.min(a, c), Math.max(b, d));
      else this.ta.setSelectionRange(c > a ? d : c, c > a ? d : c); // after the end, before the beginning
      this.revealRange(this.ta.selectionStart, this.ta.selectionStart);
      return;
    }
    this.pair = Uint32Array.from(pair.length === 4 && pair[0] > pair[2] ? [pair[2], pair[3], pair[0], pair[1]] : pair);
    this.schedulePaint();
  }

  clearPair() {
    this.pairRev++;
    clearTimeout(this.pairTimer);
    if (!this.pair) return;
    this.pair = null;
    this.pairPre.replaceChildren();
  }

  schedulePaint() {
    if ((!this.colored && !this.marks) || this.frame) return;
    this.frame = requestAnimationFrame(() => {
      this.frame = 0;
      this.paint();
    });
  }

  lineHeight() {
    return parseFloat(getComputedStyle(this.ta).lineHeight) || 20;
  }

  // setMarks marks the matches of Find in the text as it is now; null ends
  // it. The selected match gets a stronger color.
  setMarks(pairs) {
    if (!pairs && !this.marks) return;
    this.marks = pairs;
    this.marksText = this.ta.value;
    if (pairs) this.schedulePaint(); else this.markPre.replaceChildren();
  }

  paint() {
    const text = this.ta.value;
    const colors = this.colored && this.spans && text.length <= MAX_COLORED;
    this.el.classList.toggle('colored', !!colors);
    if (!colors) this.pre.textContent = '';
    if (!colors && !this.marks) return;
    if (this.lineText !== text) {
      const starts = [0];
      for (let i = text.indexOf('\n'); i !== -1; i = text.indexOf('\n', i + 1)) starts.push(i + 1);
      this.lineStarts = starts;
      this.lineText = text;
    }
    const lh = this.lineHeight();
    const ls = this.lineStarts;
    const top = this.ta.scrollTop;
    const first = Math.max(0, Math.floor(top / lh) - OVERSCAN);
    const last = Math.min(ls.length - 1, Math.ceil((top + this.ta.clientHeight) / lh) + OVERSCAN);
    const from = ls[first];
    const to = last + 1 < ls.length ? ls[last + 1] : text.length;
    const place = `translate(${-this.ta.scrollLeft}px, ${first * lh - top}px)`;

    if (colors) {
      if (this.spansText !== text) {
        this.spans = moveRanges(this.spansText, text, this.spans, 3);
        this.spansText = text;
      }
      this.pre.replaceChildren(pieces(text, from, to, this.spans, 3, (i) => {
        const el = document.createElement('span');
        el.className = 'tk' + this.spans[i + 2];
        return el;
      }));
      this.pre.style.transform = place;
    }
    if (this.pair) {
      this.pairPre.replaceChildren(pieces(text, from, to, this.pair, 2, () => h('mark', { class: this.pair.length === 2 ? 'alone' : null })));
      this.pairPre.style.transform = place;
    }
    if (this.marks) {
      if (this.marksText !== text) {
        this.marks = moveRanges(this.marksText, text, this.marks, 2);
        this.marksText = text;
      }
      const { selectionStart: a, selectionEnd: b } = this.ta;
      this.markPre.replaceChildren(pieces(text, from, to, this.marks, 2, (i) => {
        const el = document.createElement('mark');
        if (this.marks[i] === a && this.marks[i + 1] === b) el.className = 'on';
        return el;
      }));
      this.markPre.style.transform = place;
    }
  }

  renderGutter() {
    const count = this.ta.value.split('\n').length;
    if (count === this.lastCount) return;
    this.lastCount = count;
    let text = '';
    for (let i = 1; i <= count; i++) text += i + '\n';
    this.gutter.textContent = text;
    this.gutter.scrollTop = this.ta.scrollTop;
  }

  // ---- T-SQL words in capitals ----

  // wordEnded runs when a space, a bracket, a new line or the like was
  // typed after a word.
  wordEnded(e) {
    if (e.isComposing || this.raising) return;
    // Ctrl+Z of the capitals leaves the word selected, and the next letter
    // would replace it: put the caret back.
    const r = this.raised;
    if (r && e.inputType === 'historyUndo' && this.ta.selectionStart === r.start && this.ta.selectionEnd === r.end) {
      const at = Math.min(r.caret, this.ta.value.length);
      this.ta.setSelectionRange(at, at);
    }
    const line = e.inputType === 'insertLineBreak';
    if (!line && (e.inputType !== 'insertText' || !e.data || /[\p{L}\p{N}_@#$]/u.test(e.data))) return;
    let end = this.ta.selectionStart - (line ? 1 : e.data.length);
    if (e.data === '(') while (this.ta.value[end - 1] === ' ') end--; // count (
    this.raise(end);
  }

  // raise asks the worker whether the word that ends at end is T-SQL.
  raise(end) {
    if (!this.colored) return;
    const text = this.ta.value;
    if (text.length > MAX_COLORED) return;
    const word = /[A-Za-z_@0-9]+$/.exec(text.slice(Math.max(0, end - 64), end))?.[0];
    if (!word || word.length < 2 || word === word.toUpperCase()) return;
    startWorker()?.postMessage({ op: 'upper', key: this.key, text, end });
  }

  // onUpper changes the letters if the word is still there. It is a step of
  // its own for Ctrl+Z, so the user can have it back as it was typed.
  onUpper({ start, word }) {
    const ta = this.ta;
    const old = ta.value.slice(start, start + word.length);
    if (document.activeElement !== ta || old === word || old.toUpperCase() !== word) return;
    const { selectionStart: a, selectionEnd: b, selectionDirection: dir, scrollTop, scrollLeft } = ta;
    this.raising = true;
    try { this.replace(start, start + word.length, word); } finally { this.raising = false; }
    ta.setSelectionRange(a, b, dir);
    this.raised = { start, end: start + word.length, caret: b };
    ta.scrollTop = scrollTop;
    ta.scrollLeft = scrollLeft;
  }

  // run does one of commands.js as one step for Ctrl+Z.
  run(command, ...args) {
    const { selectionStart: a, selectionEnd: b, value } = this.ta;
    const r = command(value, a, b, ...args);
    if (!r) return;
    const { scrollTop, scrollLeft } = this.ta;
    this.assist?.close();
    this.replaceQuietly(r.from, r.to, r.text);
    this.ta.setSelectionRange(r.start, r.end);
    this.ta.scrollTop = scrollTop;
    this.ta.scrollLeft = scrollLeft;
  }

  // newLine is Enter: the new line starts under the text of this one.
  newLine() {
    const { selectionStart: a, selectionEnd: b, value } = this.ta;
    this.replace(a, b, '\n' + commands.indentOf(value, a));
    this.raise(a);
  }

  // onCommand handles the keys of the editing commands; true means done.
  onCommand(e) {
    if (['Shift', 'Control', 'Alt', 'Meta', 'AltGraph'].includes(e.key)) return false;
    const ctrl = (e.ctrlKey || e.metaKey) && !e.altKey;
    const k = e.key.toLowerCase();
    const chord = this.chord;
    this.chord = false;
    if (chord && !e.altKey && !e.shiftKey && (k === 'c' || k === 'u')) this.run(k === 'c' ? commands.comment : commands.uncomment); // SSMS: Ctrl+K, Ctrl+C
    else if (ctrl && !e.shiftKey && k === 'k') this.chord = true;
    else if (ctrl && (e.code === 'BracketRight' || e.key === ']' || e.key === '}')) this.askPair(e.shiftKey ? 'select' : 'go'); // SSMS: Go To Brace
    else if (ctrl && e.key === '/') this.run(commands.toggleComment);
    else if (ctrl && e.shiftKey && (k === 'u' || k === 'l')) this.run(commands.changeCase, k === 'u');
    else return false;
    e.preventDefault();
    e.stopPropagation(); // Ctrl+L alone is Estimated Plan
    return true;
  }

  onKey(e) {
    if (this.readOnly) { this.find?.onKey(e); return; }
    if (this.onCommand(e)) return;
    // Leaving a word with an arrow or running the script ends it too.
    const { selectionStart: at, selectionEnd } = this.ta;
    if (at === selectionEnd && (/^(Arrow|Home|End|Page|F5)/.test(e.key) || (e.ctrlKey && e.key.toLowerCase() === 'e')) &&
        !(this.assist?.items && /^(Arrow|Page)/.test(e.key)) && !/[\p{L}\p{N}_@#$]/u.test(this.ta.value[at] || '')) this.raise(at);
    if (this.assist?.onKey(e)) return;
    if (this.hints?.onKey(e)) return;
    if (this.find?.onKey(e)) return;
    if (e.key === 'Tab' && !e.ctrlKey && !e.altKey && !e.metaKey) {
      e.preventDefault();
      const many = this.getSelection().text.includes('\n') && this.ta.selectionStart !== this.ta.selectionEnd;
      if (e.shiftKey) this.run(commands.outdent);
      else if (many) this.run(commands.indent);
      else this.replace(this.ta.selectionStart, this.ta.selectionEnd, '    '); // SSMS default: spaces, tab size 4
    } else if (e.key === 'Enter' && !e.ctrlKey && !e.altKey && !e.metaKey && !e.shiftKey && !e.isComposing &&
        commands.indentOf(this.ta.value, this.ta.selectionStart)) {
      e.preventDefault();
      this.newLine();
    }
  }

  // replace puts text in place of a range, as if it was typed: Ctrl+Z
  // undoes it. setRangeText would clear the undo history.
  replace(from, to, text) {
    this.ta.focus();
    this.ta.setSelectionRange(from, to);
    if (document.execCommand('insertText', false, text)) return;
    this.ta.setRangeText(text, from, to, 'end');
    this.ta.dispatchEvent(new Event('input', { bubbles: true }));
  }

  // replaceQuietly is replace for a change that is not typing: no word gets
  // capitals and no list opens.
  replaceQuietly(from, to, text) {
    if (from === to && !text) return;
    this.raising = true;
    try {
      if (text) {
        if (!this.replaceLines(from, to, text)) this.replace(from, to, text);
      } else {
        this.ta.focus();
        this.ta.setSelectionRange(from, to);
        document.execCommand('delete');
      }
    } finally { this.raising = false; }
  }

  // replaceLines is replace for many lines. insertText in Chromium gets
  // slower with the square of their number (8 s for 2,000 lines); insertHTML
  // does not, and Ctrl+Z undoes it too. False when the browser cannot do it
  // or the text would not be exactly the same: then nothing has changed.
  replaceLines(from, to, text) {
    if (text.split('\n', 100).length < 100) return false;
    const ta = this.ta;
    const old = ta.value;
    const want = old.slice(0, from) + text + old.slice(to);
    ta.focus();
    ta.setSelectionRange(from, to);
    const html = text.replace(/[&<>]/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;' }[c]));
    if (!document.execCommand('insertHTML', false, html)) return false;
    if (ta.value === want) return true;
    document.execCommand('undo');
    if (ta.value !== old) ta.value = old;
    return false;
  }

  // offsetAt gives the character at a point of the window, or -1 where
  // there is no text.
  offsetAt(x, y) {
    const text = this.ta.value;
    const box = this.ta.getBoundingClientRect();
    const st = getComputedStyle(this.ta);
    let line = Math.floor((y - box.top - parseFloat(st.paddingTop) + this.ta.scrollTop) / this.lineHeight());
    if (line < 0) return -1;
    let start = 0;
    for (; line > 0; line--) {
      const n = text.indexOf('\n', start);
      if (n < 0) return -1;
      start = n + 1;
    }
    let end = text.indexOf('\n', start);
    if (end < 0) end = text.length;
    if (end === start || end - start > 20000) return -1;
    const probe = h('span', { class: 'probe', text: text.slice(start, end) });
    this.layer.parentElement.append(probe);
    const range = document.createRange();
    const left = probe.getBoundingClientRect().left;
    const at = x - box.left - parseFloat(st.paddingLeft) + this.ta.scrollLeft;
    const width = (n) => { range.setStart(probe.firstChild, 0); range.setEnd(probe.firstChild, n); return range.getBoundingClientRect().right - left; };
    let lo = 0, hi = end - start; // the first character that ends after the point
    if (at < 0 || width(hi) <= at) lo = -1;
    else while (lo < hi) { const mid = (lo + hi) >> 1; if (width(mid + 1) > at) hi = mid; else lo = mid + 1; }
    probe.remove();
    return lo < 0 ? -1 : start + lo;
  }

  // caretPoint gives the place of a character in the window: its left edge
  // and the top and bottom of its line.
  caretPoint(offset) {
    const text = this.ta.value;
    const lineStart = text.lastIndexOf('\n', offset - 1) + 1;
    const line = text.slice(0, lineStart).split('\n').length - 1;
    const probe = h('span', { class: 'probe', text: text.slice(lineStart, offset) });
    this.layer.parentElement.append(probe);
    const width = probe.getBoundingClientRect().width;
    probe.remove();
    const box = this.ta.getBoundingClientRect();
    const st = getComputedStyle(this.ta);
    const lh = this.lineHeight();
    const top = box.top + parseFloat(st.paddingTop) + line * lh - this.ta.scrollTop;
    return { x: box.left + parseFloat(st.paddingLeft) + width - this.ta.scrollLeft, top, bottom: top + lh, box };
  }
}
