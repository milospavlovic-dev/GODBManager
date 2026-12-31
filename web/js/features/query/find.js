import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { compile, escapeRegex, findAll, matchAt, replacer } from './search.js';

// Find is the Find and Replace bar above one editor (Ctrl+F, Ctrl+H, F3).
// All matches are marked in the editor; the current one is its selection,
// as in SSMS, so it is also what Execute would run.

const TIMEOUT = 2000; // ms a regular expression may take
const DELAY = 100;    // ms after the last change of the script

// What was searched for last; F3 goes on with it in every tab.
const last = { find: '', replace: '', matchCase: false, word: false, regex: false };

export class Find {
  constructor(editor) {
    this.editor = editor;
    this.ta = editor.ta;
    this.found = null; // { key, text, pairs } of the last search
    this.note = '';    // said once, after the count
    this.picked = null; // the match that was selected last

    this.find = h('input', { type: 'text', class: 'find-text', spellcheck: 'false', autocomplete: 'off', placeholder: t.find, 'aria-label': t.find });
    this.repl = h('input', { type: 'text', class: 'find-text', spellcheck: 'false', autocomplete: 'off', placeholder: t.replaceWith, 'aria-label': t.replaceWith });
    this.count = h('span', { class: 'find-count', role: 'status' });
    const toggle = (name, text, title) => h('button', { class: 'toggle', text, title, 'aria-label': title, 'aria-pressed': 'false', onclick: () => this.toggle(name) });
    this.toggles = {
      matchCase: toggle('matchCase', 'Aa', t.findCase),
      word: toggle('word', 'ab', t.findWord),
      regex: toggle('regex', '.*', t.findRegex),
    };
    this.toggles.word.classList.add('find-word');
    const button = (text, title, fn, cls = null) => h('button', { class: cls, text, title, 'aria-label': title, onclick: fn });
    this.more = button('▸', t.findToggleReplace, () => this.showReplace(this.row.hidden));
    this.row = h('div', { class: 'find-row', hidden: true },
      h('span', { class: 'find-more' }), this.repl,
      h('button', { text: t.replace, title: t.replaceTitle, onclick: () => this.replaceOne() }),
      h('button', { text: t.replaceAll, title: t.replaceAllTitle, onclick: () => this.replaceAll() }));
    this.more.classList.add('find-more');
    this.more.disabled = editor.readOnly;
    this.el = h('div', { class: 'find', role: 'search', 'aria-label': t.findReplace, hidden: true },
      h('div', { class: 'find-row' }, this.more, this.find, ...Object.values(this.toggles),
        button('↑', t.findPrevious, () => this.go(-1)), button('↓', t.findNext, () => this.go(1)),
        this.count, h('span', { class: 'spacer' }), button('✕', t.findClose, () => this.close())),
      this.row);
    editor.el.before(this.el);

    this.find.addEventListener('input', () => this.typed());
    this.repl.addEventListener('input', () => { last.replace = this.repl.value; });
    this.el.addEventListener('keydown', (e) => this.onBarKey(e));
    this.ta.addEventListener('input', () => { if (this.isOpen) this.later(); });
    // A selection the user makes is theirs, even of the same text.
    this.ta.addEventListener('pointerdown', () => { this.picked = null; });
    this.ta.addEventListener('keydown', (e) => { if (e.shiftKey && /^(Arrow|Home|End|Page)/.test(e.key) || (e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'a') this.picked = null; });
    this.onSelection = () => { if (this.isOpen && this.found) this.show(); };
    document.addEventListener('selectionchange', this.onSelection);
    editor.find = this;
  }

  dispose() {
    clearTimeout(this.timer);
    document.removeEventListener('selectionchange', this.onSelection);
    this.editor.find = null;
  }

  // madeSelection says whether what is selected is a match that Find chose,
  // not something the user selected to run.
  get madeSelection() {
    const p = this.picked;
    return !!p && this.ta.selectionStart === p[0] && this.ta.selectionEnd === p[1];
  }

  get isOpen() { return !this.el.hidden; }

  // open shows the bar and searches for the selected text, or for what was
  // searched last (always that when take is false).
  open(replace = false, take = true) {
    if (this.editor.readOnly) replace = false;
    if (this.isOpen && document.activeElement === this.find && replace && !this.row.hidden) return this.repl.focus();
    const inBar = this.el.contains(document.activeElement);
    if (!this.isOpen) {
      this.find.value = last.find;
      this.repl.value = last.replace;
      this.showReplace(false);
      this.el.hidden = false;
    }
    if (replace) this.showReplace(true);
    if (take && !inBar) this.takeSelection();
    this.showToggles();
    this.find.focus();
    this.find.select();
    this.refresh();
  }

  close() {
    clearTimeout(this.timer);
    this.el.hidden = true;
    this.found = null;
    this.note = '';
    this.editor.setMarks(null);
    this.ta.focus();
  }

  // takeSelection makes the selected text the one to find, unless it is a
  // match already (of an expression, for example).
  takeSelection() {
    const { selectionStart: a, selectionEnd: b, value } = this.ta;
    const s = value.slice(a, b);
    if (!s || s.includes('\n') || s.length > 1000) return false;
    if (last.find) {
      try {
        const m = matchAt(value, compile(last, 'y'), a);
        if (m && m[0].length === b - a) return true;
      } catch { /* not a valid expression: take the selection */ }
    }
    last.find = this.find.value = last.regex ? escapeRegex(s) : s;
    return true;
  }

  showReplace(on) {
    this.row.hidden = !on;
    this.more.textContent = on ? '▾' : '▸';
    this.more.setAttribute('aria-expanded', String(on));
  }

  showToggles() {
    for (const [name, b] of Object.entries(this.toggles)) b.setAttribute('aria-pressed', String(last[name]));
  }

  toggle(name) {
    last[name] = !last[name];
    this.showToggles();
    this.typed();
  }

  // onKey is for keys in the editor, after the list and the hints.
  onKey(e) {
    if (e.key !== 'Escape' || !this.isOpen) return false;
    e.preventDefault();
    this.close();
    return true;
  }

  onBarKey(e) {
    if (e.isComposing) return;
    const input = e.target === this.find || e.target === this.repl;
    if (e.key === 'Escape') this.close();
    else if (e.key === 'Enter' && input && !e.ctrlKey && !e.altKey) {
      if (e.target === this.repl && !e.shiftKey) this.replaceOne();
      else this.go(e.shiftKey ? -1 : 1);
    } else if (e.altKey && !e.ctrlKey && !e.metaKey) {
      const act = { c: () => this.toggle('matchCase'), w: () => this.toggle('word'), e: () => this.toggle('regex'),
        r: () => !this.row.hidden && this.replaceOne(), a: () => !this.row.hidden && this.replaceAll() }[e.key.toLowerCase()];
      if (!act) return;
      act();
    } else return;
    e.preventDefault();
    e.stopPropagation();
  }

  // typed searches while the text to find is written: the selection moves
  // to the first match from where it is.
  async typed() {
    last.find = this.find.value;
    this.note = '';
    const f = await this.search();
    if (!f) return;
    const { pairs } = f;
    if (pairs.length) this.select(this.nearest(pairs, this.ta.selectionStart));
    this.show();
  }

  later() {
    clearTimeout(this.timer);
    this.timer = setTimeout(() => this.refresh(), DELAY);
  }

  async refresh() {
    clearTimeout(this.timer);
    if (await this.search()) this.show();
  }

  // search gives the matches in the script as it is now, or null when
  // there are none to give; the bar then says why.
  async search() {
    const q = { ...last };
    if (!q.find) {
      this.found = null;
      this.say('');
      return null;
    }
    const key = JSON.stringify([q.find, q.matchCase, q.word, q.regex]);
    const text = this.ta.value;
    if (this.found?.key === key && this.found.text === text) return this.found;
    let pairs;
    try {
      pairs = q.regex ? await inWorker(key, text, q) : findAll(text, q);
    } catch (err) {
      if (err.gone) return null; // a newer search took over
      this.found = null;
      this.say(err.slow ? t.findSlow : err.message.replace(/^Invalid regular expression: (\/.*\/\w*: )?/s, t.findInvalid), true);
      return null;
    }
    if (this.ta.value !== text) return this.search(); // changed meanwhile
    this.found = { key, text, pairs };
    return this.found;
  }

  // nearest is the index of the first match that starts at or after a place;
  // the first match of all when there is none.
  nearest(pairs, at) {
    const i = lowerBound(pairs, at);
    return i * 2 < pairs.length ? i : 0;
  }

  // current is the index of the match that is selected, or -1.
  current(pairs) {
    const { selectionStart: a, selectionEnd: b } = this.ta;
    const i = lowerBound(pairs, a);
    return pairs[i * 2] === a && pairs[i * 2 + 1] === b ? i : -1;
  }

  // go selects the next (1) or the previous (-1) match, around the end.
  async go(dir) {
    if (!this.isOpen && !last.find) return this.open();
    this.note = '';
    const f = await this.search();
    if (!f) { if (!this.isOpen && last.find) this.open(false, false); return; } // it says what is wrong
    const { pairs } = f;
    const n = pairs.length / 2;
    if (!n) { if (!this.isOpen) this.open(false, false); else this.show(); return; }
    const cur = this.current(pairs);
    const at = this.ta.selectionStart;
    let i = cur >= 0 ? cur + dir : lowerBound(pairs, at) - (dir < 0 ? 1 : 0);
    if (cur < 0 && dir < 0) while (i >= 0 && pairs[i * 2 + 1] > at) i--; // the caret is inside it
    if (i >= n || i < 0) {
      this.note = dir > 0 ? t.findFromTop : t.findFromEnd;
      i = dir > 0 ? 0 : n - 1;
    }
    this.select(i);
    this.show();
  }

  // goSelected finds the next place of the selected text (Ctrl+F3).
  async goSelected(dir) {
    const { selectionStart: a, selectionEnd: b, value } = this.ta;
    if (a === b) { // the word at the caret
      const from = a - /[\p{L}\p{N}_@#$]*$/u.exec(value.slice(Math.max(0, a - 200), a))[0].length;
      const to = a + /^[\p{L}\p{N}_@#$]*/u.exec(value.slice(a, a + 200))[0].length;
      if (from === to) return;
      this.ta.setSelectionRange(from, to);
    }
    if (!this.takeSelection()) return;
    this.find.value = last.find;
    return this.go(dir);
  }

  select(i) {
    const { pairs } = this.found;
    this.ta.setSelectionRange(pairs[i * 2], pairs[i * 2 + 1]);
    this.picked = pairs[i * 2] === pairs[i * 2 + 1] ? null : [pairs[i * 2], pairs[i * 2 + 1]];
    this.editor.revealRange(pairs[i * 2], pairs[i * 2 + 1]);
  }

  // show writes the count and marks the matches.
  show() {
    if (!this.isOpen || !this.found) return;
    const { text, pairs } = this.found;
    if (text !== this.ta.value) return; // refresh is on its way
    const n = pairs.length / 2;
    const cur = this.current(pairs);
    if (cur < 0 && n) this.note = '';
    this.say(n ? (cur >= 0 ? t.findCount(cur + 1, n) : t.findTotal(n)) + (this.note && ' · ' + this.note) : this.note || t.findNone, !n && !this.note, pairs);
  }

  say(text, bad = false, pairs = null) {
    this.count.textContent = text;
    this.count.title = text;
    this.count.classList.toggle('bad', bad);
    this.find.setAttribute('aria-invalid', String(bad));
    this.editor.setMarks(this.isOpen ? pairs : null);
  }

  // ---- replace ----

  // edit changes the script and gives the focus back to the bar.
  edit(from, to, text) {
    const back = document.activeElement;
    this.editor.replaceQuietly(from, to, text);
    if (this.el.contains(back)) back.focus();
  }

  // replaceOne replaces the selected match and goes to the next one. When
  // no match is selected it only finds the next, as in SSMS.
  async replaceOne() {
    const f = await this.search();
    if (!f) return;
    const i = this.current(f.pairs);
    if (i < 0) return this.go(1);
    const a = f.pairs[i * 2], b = f.pairs[i * 2 + 1];
    const text = replacer(last, this.repl.value)(f.text, a);
    if (text === null) return;
    this.edit(a, b, text);
    const end = a + text.length;
    const g = await this.search();
    if (!g) return;
    this.note = '';
    if (g.pairs.length) {
      const from = a === b ? end + 1 : end; // $ would match here again
      if (lowerBound(g.pairs, from) * 2 >= g.pairs.length) this.note = t.findFromTop;
      this.select(this.nearest(g.pairs, from));
    }
    this.show();
  }

  // replaceAll is one change of the script, so one Ctrl+Z takes it back.
  async replaceAll() {
    const f = await this.search();
    if (!f || !f.pairs.length) return;
    const { text, pairs } = f;
    const one = replacer(last, this.repl.value);
    const out = [];
    const from = pairs[0];
    const to = pairs[pairs.length - 1];
    const caret = this.ta.selectionStart;
    const { scrollTop, scrollLeft } = this.ta;
    let pos = from, shift = 0;
    for (let i = 0; i < pairs.length; i += 2) {
      const s = one(text, pairs[i]) ?? text.slice(pairs[i], pairs[i + 1]);
      out.push(text.slice(pos, pairs[i]), s);
      pos = pairs[i + 1];
      if (pairs[i] < caret) shift += s.length - (Math.min(pos, caret) - pairs[i]);
    }
    this.edit(from, to, out.join(''));
    this.ta.setSelectionRange(caret + shift, caret + shift);
    this.ta.scrollTop = scrollTop;
    this.ta.scrollLeft = scrollLeft;
    const g = await this.search();
    if (!g) return;
    clearTimeout(this.timer); // the refresh would write over the message
    this.say(t.replaced(pairs.length / 2), false, g.pairs);
    this.found = null; // keeps the message until the next search
  }
}

// lowerBound is the index of the first match that starts at or after a
// place.
function lowerBound(pairs, at) {
  let lo = 0, hi = pairs.length / 2;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (pairs[mid * 2] < at) lo = mid + 1; else hi = mid;
  }
  return lo;
}

// ---- regular expressions, in a worker of their own ----

let worker = null;
let job = null; // the one on its way: { id, key, text, promise, resolve, reject, timer }
let nextJob = 0;

function inWorker(key, text, q) {
  if (job?.key === key && job.text === text) return job.promise;
  if (job) stop({ gone: true });
  if (!worker) {
    worker = new Worker(new URL('./search.worker.js', import.meta.url), { type: 'module' });
    worker.onmessage = ({ data }) => {
      if (data.id !== job?.id) return;
      const j = job;
      job = null;
      clearTimeout(j.timer);
      if (data.error) j.reject(new Error(data.error)); else j.resolve(data.pairs);
    };
    worker.onerror = () => stop({ message: t.findFailed });
  }
  const j = job = { id: ++nextJob, key, text };
  j.promise = new Promise((resolve, reject) => Object.assign(j, { resolve, reject }));
  j.timer = setTimeout(() => stop({ slow: true }), TIMEOUT);
  worker.postMessage({ id: j.id, text, q });
  return j.promise;
}

// stop ends the worker, the only way to stop an expression.
function stop(why) {
  const j = job;
  job = null;
  worker?.terminate();
  worker = null;
  if (!j) return;
  clearTimeout(j.timer);
  j.reject(Object.assign(new Error(why.message || ''), why));
}
