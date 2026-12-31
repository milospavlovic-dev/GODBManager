// Editing commands of the editor. Each takes the text and the selection and
// returns { from, to, text, start, end }: what to put where, and the new
// selection; or null when there is nothing to do.

const TAB = '    '; // SSMS default: spaces, tab size 4

// lines gives the whole lines the selection touches. A selection that ends
// at the start of a line does not touch that line.
function lines(text, a, b) {
  const from = text.lastIndexOf('\n', a - 1) + 1;
  const last = b > a && text[b - 1] === '\n' ? b - 1 : b;
  let to = text.indexOf('\n', last);
  if (to < 0) to = text.length;
  return { from, to, list: text.slice(from, to).split('\n') };
}

// change runs fn on every line. fn returns the new line; the selection stays
// on the same text.
function change(text, a, b, fn) {
  const { from, to, list } = lines(text, a, b);
  const out = list.map(fn);
  const now = out.join('\n');
  if (now === text.slice(from, to)) return null;
  if (list.length > 1) return { from, to, text: now, start: from, end: from + now.length };
  // One line: the caret moves with the text after the change.
  const d = now.length - (to - from);
  const move = (x) => Math.max(from, x + d);
  return { from, to, text: now, start: move(a), end: move(b) };
}

const commented = /^[ \t]*--/;

export function comment(text, a, b) { return change(text, a, b, (l) => '--' + l); }
export function uncomment(text, a, b) { return change(text, a, b, (l) => l.replace(/^([ \t]*)--/, '$1')); }

export function toggleComment(text, a, b) {
  const used = lines(text, a, b).list.filter((l) => l.trim());
  return (used.length && used.every((l) => commented.test(l)) ? uncomment : comment)(text, a, b);
}

export function indent(text, a, b) { return change(text, a, b, (l) => (l ? TAB + l : l)); }

export function outdent(text, a, b) { return change(text, a, b, (l) => l.replace(/^(\t| {1,4})/, '')); }

export function changeCase(text, a, b, upper) {
  const s = text.slice(a, b), now = upper ? s.toUpperCase() : s.toLowerCase();
  return now === s ? null : { from: a, to: b, text: now, start: a, end: a + now.length };
}

// indentOf is the white space a new line after the caret starts with.
export function indentOf(text, at) {
  return /^[ \t]*/.exec(text.slice(text.lastIndexOf('\n', at - 1) + 1, at))[0];
}
