// Reading of XML and JSON values: which one a text is, an indented form and
// the colors for the editor. Nothing here changes a value; text that is cut
// or not valid is laid out as far as it goes.

const XML_TOKEN = /<!--[\s\S]*?(?:-->|$)|<!\[CDATA\[[\s\S]*?(?:\]\]>|$)|<\?[\s\S]*?(?:\?>|$)|<[^>"']*(?:(?:"[^"]*"|'[^']*')[^>"']*)*>?|[^<]+/g;
const JSON_TOKEN = /"[^"\\]*(?:\\[\s\S][^"\\]*)*"?|[[\]{},:]|[^\s"[\]{},:]+/g;

// FOR XML and FOR JSON give a result in pieces under these names.
export const inPieces = (column) => /^(XML|JSON)_F52E2B61-18A1-11d1-B105-00805F49916B$/i.exec(column.name)?.[1].toLowerCase() || '';

// linkOf says what a column always holds: 'xml', 'json' or ''.
export const linkOf = (column) => (/^(xml|json)$/i.test(column.type) ? column.type.toLowerCase() : inPieces(column));

export const isPlan = (text) => /^\s*(?:<\?xml[^>]*>\s*)?<ShowPlanXML[\s>]/.test(text.slice(0, 1000));

// kindOf guesses what a value is: 'xml', 'json' or 'text'.
export function kindOf(text) {
  if (/^\s*</.test(text)) return /^\s*<(?:[\p{L}_][^<]*|!--[\s\S]*|\?[\s\S]*)>\s*$/u.test(text) || /^\s*<[\p{L}_?!][\s\S]*>\s*$/u.test(text) ? 'xml' : 'text';
  if (/^\s*[[{]/.test(text)) { try { JSON.parse(text); return 'json'; } catch { /* only looks like it */ } }
  return 'text';
}

export function format(kind, text) {
  return kind === 'xml' ? formatXml(text) : kind === 'json' ? formatJson(text) : text.replace(/\r\n?/g, '\n');
}

// formatXml puts every element on its own line. An element that has text
// stays as it is with all that is in it, for there blanks have a meaning.
export function formatXml(text) {
  const tokens = [];
  const stack = [];
  for (const [s] of text.matchAll(XML_TOKEN)) {
    const top = stack[stack.length - 1];
    let type = 'other';
    if (s[0] !== '<' || s.startsWith('<![CDATA[')) {
      type = 'text';
      if (top && (s[0] === '<' || s.trim())) top.keep = true;
    } else if (s.startsWith('</')) type = 'close';
    else if (/^<[^?!]/.test(s) && !s.endsWith('/>')) type = 'open';
    const tk = { type, s, keep: type === 'open' && /\sxml:space\s*=\s*["']preserve/.test(s), kids: 0 };
    if (type === 'close') {
      const open = stack.pop();
      if (open && !open.kids) open.keep = true;
    } else if (top && type !== 'text') top.kids++;
    if (type === 'open') stack.push(tk);
    tokens.push(tk);
  }
  for (const tk of stack) tk.keep &&= tk.kids === 0; // never closed: the text was cut
  const out = [];
  let depth = 0, inside = 0; // inside: open elements since one that is kept
  for (const { type, s, keep } of tokens) {
    if (inside) {
      out[out.length - 1] += s;
      if (type === 'open') inside++; else if (type === 'close') inside--;
      continue;
    }
    if (type === 'text' && s[0] !== '<' && !s.trim()) continue;
    if (type === 'close') depth = Math.max(0, depth - 1);
    out.push('  '.repeat(Math.min(depth, 100)) + (type === 'text' ? s.trim() : s));
    if (type !== 'open') continue;
    if (keep) inside = 1; else depth++;
  }
  return out.join('\n').replace(/\r\n?/g, '\n');
}

// formatJson works on the text itself: numbers keep all their digits and
// a key that is there twice stays twice, unlike with JSON.parse.
export function formatJson(text) {
  const out = [];
  let depth = 0, prev = '';
  const line = () => '\n' + '  '.repeat(Math.min(depth, 100));
  for (const [s] of text.matchAll(JSON_TOKEN)) {
    if (s === '}' || s === ']') {
      depth = Math.max(0, depth - 1);
      if (prev !== '{' && prev !== '[') out.push(line());
      out.push(s);
    } else if (s === ',') out.push(s);
    else if (s === ':') out.push(': ');
    else {
      if (prev === '{' || prev === '[' || prev === ',') out.push(line());
      else if (prev && prev !== ':') out.push('\n'); // one value after another
      out.push(s);
      if (s === '{' || s === '[') depth++;
    }
    prev = s;
  }
  return out.join('');
}

// ---- colors, as [start, end, class] with the classes of the editor ----

const KEYWORD = 1, OPERATOR = 2, STRING = 4, COMMENT = 5, NUMBER = 6, NAME = 9;

export function colorJson(text) {
  const out = [];
  for (const m of text.matchAll(JSON_TOKEN)) {
    const s = m[0], end = m.index + s.length;
    let c = OPERATOR;
    if (s[0] === '"') {
      let i = end;
      while (/\s/.test(text[i] || '')) i++;
      c = text[i] === ':' ? NAME : STRING;
    } else if (/^[-\d]/.test(s)) c = NUMBER;
    else if (/^\w/.test(s)) c = KEYWORD;
    out.push(m.index, end, c);
  }
  return Uint32Array.from(out);
}

export function colorXml(text) {
  const out = [];
  const inTag = /("[^"]*"?|'[^']*'?)|([^\s=<>/?"']+)|[<>/?=]+/g;
  for (const m of text.matchAll(XML_TOKEN)) {
    const s = m[0], at = m.index;
    if (s[0] !== '<') continue;
    if (s.startsWith('<!--')) { out.push(at, at + s.length, COMMENT); continue; }
    if (s.startsWith('<!')) { out.push(at, at + s.length, OPERATOR); continue; }
    let first = true;
    for (const p of s.matchAll(inTag)) {
      const c = p[1] ? KEYWORD : p[2] ? (first ? NAME : STRING) : OPERATOR;
      if (p[2]) first = false;
      out.push(at + p.index, at + p.index + p[0].length, c);
    }
  }
  return Uint32Array.from(out);
}
