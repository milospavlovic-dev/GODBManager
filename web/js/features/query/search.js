// Searching in a script for Find and Replace (find.js). No DOM here: the
// search worker (search.worker.js) uses the same code.
//
// A query is { find, matchCase, word, regex }.

// A part of a T-SQL name, so that "whole word" finds Id but not @Id or #Id.
const WORD = '[0-9A-Z_a-z@#$\\u00aa\\u00b5\\u00ba\\u00c0-\\u1fff\\u2c00-\\ud7ff]';

export function escapeRegex(s) { return s.replace(/[\\^$.*+?()[\]{}|/]/g, '\\$&'); }

// compile gives the RegExp of a query; it throws SyntaxError when the
// expression is not valid. ^ and $ match at every line.
export function compile(q, flags = 'g') {
  let src = q.regex ? q.find : escapeRegex(q.find);
  flags += q.matchCase ? 'm' : 'im';
  let unicode = 'u';
  if (q.regex) {
    // Strict mode refuses escapes like \- or \_ that people do write.
    try { new RegExp(src, 'u'); } catch { new RegExp(src); unicode = ''; }
  }
  if (q.word) src = `(?:(?<!${WORD})|(?!${WORD}))(?:${src})(?:(?!${WORD})|(?<!${WORD}))`;
  return new RegExp(src, flags + unicode);
}

// findAll gives the matches as a Uint32Array [start, end, start, end, ...].
export function findAll(text, q) {
  const re = compile(q);
  const out = [];
  for (let m; (m = re.exec(text));) {
    const end = m.index + m[0].length;
    out.push(m.index, end);
    if (!m[0].length) {
      if (end >= text.length) break;
      re.lastIndex = end + 1; // an empty match, like ^
    }
  }
  return Uint32Array.from(out);
}

// matchAt gives the match of a query that starts at a place, or null.
export function matchAt(text, re, at) {
  re.lastIndex = at;
  return re.exec(text);
}

// replacer returns a function (text, start) => the new text of the match
// there. In a regular expression $1, ${name}, $&, $$, \n and \t work.
export function replacer(q, template) {
  if (!q.regex) return () => template;
  const re = compile(q, 'y');
  return (text, start) => {
    const m = matchAt(text, re, start);
    if (!m) return null;
    return template.replace(/\\([nt\\])|\$(?:([$&])|(\d{1,2})|\{(\w+)\}|<(\w+)>)/g, (all, esc, sign, num, ...rest) => {
      if (esc) return { n: '\n', t: '\t', '\\': '\\' }[esc];
      if (sign) return sign === '$' ? '$' : m[0];
      if (num) {
        if (+num > 0 && +num < m.length) return m[+num] ?? '';
        const d = +num[0]; // $12 with one group is $1 and a 2
        return num.length === 2 && d > 0 && d < m.length ? (m[d] ?? '') + num[1] : +num === 0 ? m[0] : all;
      }
      const name = rest[0] ?? rest[1];
      if (/^\d+$/.test(name)) return +name < m.length ? m[+name] ?? '' : all;
      return m.groups && name in m.groups ? m.groups[name] ?? '' : all;
    });
  };
}
