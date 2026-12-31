import { t } from '../../i18n/en.js';
import { zip } from '../../core/zip.js';

// Export of a result set: the rows the grid already has become a file in
// the browser. Values are the display strings of the grid; Column.kind says
// which of them are numbers and dates.

export const FORMATS = {
  csv: { label: t.saveCsv, ext: 'csv', type: 'text/csv', text: (c, r) => delimited(c, r, ',') },
  csv2: { label: t.saveCsvSemicolon, ext: 'csv', type: 'text/csv', text: (c, r) => delimited(c, r, ';') },
  tab: { label: t.saveTab, ext: 'txt', type: 'text/plain', text: (c, r) => delimited(c, r, '\t') },
  json: { label: t.saveJson, ext: 'json', type: 'application/json', text: json },
  xlsx: { label: t.saveXlsx, ext: 'xlsx' },
};

const NO_NAME = '(No column name)';
const SLICE = 25; // ms of work before the page may draw again

// exportRows gives { blob, cut, cell }: cut is how many values may have been
// cut by the server for the grid, cell how many did not fit an Excel cell.
export async function exportRows(format, columns, rows, widths = []) {
  const f = FORMATS[format];
  const stat = { cut: countCut(columns, rows), cell: 0 };
  if (format === 'xlsx') return { blob: await xlsx(columns, rows, widths, stat), ...stat };
  const parts = [];
  for await (const s of paced(f.text(columns, rows))) parts.push(new Blob([s])); // UTF-8 at once: half the memory
  return { blob: new Blob(parts, { type: f.type }), ...stat };
}

// paced gives the pieces of an export in chunks of about 1 MB and lets the
// page breathe.
async function* paced(pieces) {
  let buf = [], size = 0, from = performance.now();
  for (const s of pieces) {
    buf.push(s);
    size += s.length;
    const late = performance.now() - from > SLICE;
    if (size > 1 << 20 || late) {
      yield buf.join('');
      buf = [];
      size = 0;
    }
    if (late) {
      await new Promise((r) => { setTimeout(r); });
      from = performance.now();
    }
  }
  if (buf.length) yield buf.join('');
}

// The server cuts long values for the grid (internal/engine/mssql/values.go).
function countCut(columns, rows) {
  const max = columns.map((c) => (c.type === 'xml' ? 2 * 1024 * 1024 : 65535));
  let n = 0;
  for (const r of rows) for (let c = 0; c < r.length; c++) if (r[c] !== null && r[c].length >= max[c]) n++;
  return n;
}

// ---- CSV and text ----

// delimited writes RFC 4180 with a byte order mark, so that Excel reads
// UTF-8. NULL is an empty field and an empty string is "", so the two can
// be told apart.
function* delimited(columns, rows, sep) {
  const special = new RegExp(`["\\r\\n${sep}]|^\\s|\\s$`);
  const field = (v) => (v === null ? '' : v === '' || special.test(v) ? '"' + v.replaceAll('"', '""') + '"' : v);
  // A line with only one NULL would be an empty line, which readers skip.
  const line = columns.length === 1 ? (r) => (r[0] === null ? '""' : field(r[0])) + '\r\n' : (r) => r.map(field).join(sep) + '\r\n';
  yield '\ufeff' + columns.map((c) => field(c.name || NO_NAME)).join(sep) + '\r\n';
  for (const r of rows) yield line(r);
}

// ---- JSON ----

const NUMBER = /^-?(0|[1-9]\d*)(\.\d+)?(E[+-]?\d+)?$/i;

// json writes an array with one object per row. Numbers keep all their
// digits, dates are ISO 8601, bit is true or false.
function* json(columns, rows) {
  const keys = uniqueNames(columns).map((n) => JSON.stringify(n) + ':');
  const value = columns.map(({ kind }) => {
    if (kind === 'number') return (v) => (NUMBER.test(v) ? v : JSON.stringify(v));
    if (kind === 'bool') return (v) => (v === '1' ? 'true' : 'false');
    if (kind === 'datetime' || kind === 'datetimeoffset') return (v) => '"' + v.replace(' ', 'T').replace(' ', '') + '"';
    return (v) => JSON.stringify(v);
  });
  yield '[';
  for (let i = 0; i < rows.length; i++) {
    yield (i ? ',\n{' : '\n{') + rows[i].map((v, c) => keys[c] + (v === null ? 'null' : value[c](v))).join(',') + '}';
  }
  yield '\n]\n';
}

// uniqueNames names the columns without a name and tells apart the ones
// with the same name: a second Id would replace the first.
function uniqueNames(columns) {
  const used = new Set(columns.map((c) => c.name));
  const seen = new Set();
  return columns.map((c, i) => {
    let name = c.name || `Column${i + 1}`;
    if (seen.has(name) || (!c.name && used.has(name))) {
      let n = 2;
      while (used.has(`${name}_${n}`) || seen.has(`${name}_${n}`)) n++;
      name = `${name}_${n}`;
    }
    seen.add(name);
    return name;
  });
}

// ---- Excel ----

const MAX_ROWS = 1048576, MAX_COLS = 16384, MAX_CELL = 32767;
const XML = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n';
const MAIN = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main';
const REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const PKG = 'http://schemas.openxmlformats.org/package/2006';
// Cell styles, by their place in cellXfs.
const HEAD = 1, DATE = 2, DATETIME = 3, DATETIME_MS = 4, TIME = 5, TIME_MS = 6, TEXT = 7;
const FMT = [null, null, 'yyyy\\-mm\\-dd', 'yyyy\\-mm\\-dd\\ hh:mm:ss', 'yyyy\\-mm\\-dd\\ hh:mm:ss.000', 'hh:mm:ss', 'hh:mm:ss.000'];

async function xlsx(columns, rows, widths, stat) {
  if (columns.length > MAX_COLS) throw new Error(t.saveTooWide);
  const sheets = []; // [first row, end row] of each; one sheet has a limit
  for (let a = 0; a === 0 || a < rows.length; a += MAX_ROWS - 1) sheets.push([a, Math.min(rows.length, a + MAX_ROWS - 1)]);
  const ids = sheets.map((_, i) => i + 1);
  const files = [
    ['[Content_Types].xml', `<Types xmlns="${PKG}/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` +
      '<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>' +
      ids.map((i) => `<Override PartName="/xl/worksheets/sheet${i}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`).join('') + '</Types>'],
    ['_rels/.rels', `<Relationships xmlns="${PKG}/relationships"><Relationship Id="rId1" Type="${REL}/officeDocument" Target="xl/workbook.xml"/></Relationships>`],
    ['xl/workbook.xml', `<workbook xmlns="${MAIN}" xmlns:r="${REL}"><sheets>` + ids.map((i) => `<sheet name="Results${i > 1 ? ' ' + i : ''}" sheetId="${i}" r:id="rId${i}"/>`).join('') + '</sheets></workbook>'],
    ['xl/_rels/workbook.xml.rels', `<Relationships xmlns="${PKG}/relationships">` + ids.map((i) => `<Relationship Id="rId${i}" Type="${REL}/worksheet" Target="worksheets/sheet${i}.xml"/>`).join('') +
      `<Relationship Id="rId${ids.length + 1}" Type="${REL}/styles" Target="styles.xml"/></Relationships>`],
    ['xl/styles.xml', styles()],
  ].map(([name, text]) => ({ name, chunks: [XML + text] }));
  sheets.forEach(([a, b], i) => files.push({ name: `xl/worksheets/sheet${i + 1}.xml`, chunks: paced(sheet(columns, rows, a, b, widths, stat)) }));
  try {
    return await zip(files, 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet');
  } catch (err) {
    throw err instanceof RangeError ? new Error(t.saveTooBig) : err;
  }
}

function styles() {
  const own = FMT.map((f, i) => f && `<numFmt numFmtId="${164 + i}" formatCode="${f}"/>`).filter(Boolean);
  const xf = [0, 0, ...[DATE, DATETIME, DATETIME_MS, TIME, TIME_MS].map((i) => 164 + i), 49].map((id, i) =>
    `<xf numFmtId="${id}" fontId="${i === HEAD ? 1 : 0}" fillId="0" borderId="0" xfId="0"${id ? ' applyNumberFormat="1"' : ''}${i === HEAD ? ' applyFont="1"' : ''}/>`);
  const font = '<sz val="11"/><name val="Calibri"/><family val="2"/>';
  return `<styleSheet xmlns="${MAIN}"><numFmts count="${own.length}">${own.join('')}</numFmts>` +
    `<fonts count="2"><font>${font}</font><font><b/>${font}</font></fonts>` +
    '<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>' +
    '<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>' +
    '<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>' +
    `<cellXfs count="${xf.length}">${xf.join('')}</cellXfs>` +
    '<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles></styleSheet>';
}

function* sheet(columns, rows, a, b, widths, stat) {
  const letters = columns.map((_, i) => columnLetters(i));
  const cells = columns.map((c) => cellWriter(c.kind, stat));
  yield `${XML}<worksheet xmlns="${MAIN}"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`;
  if (columns.length) {
    yield '<cols>' + columns.map((c, i) => `<col min="${i + 1}" max="${i + 1}" width="${Math.min(80, Math.max(9, (widths[i] || 80) / 7.5)).toFixed(1)}" customWidth="1"/>`).join('') + '</cols>';
  }
  yield '<sheetData><row r="1">' + columns.map((c, i) => `<c r="${letters[i]}1" s="${HEAD}" t="inlineStr"><is>${inline(c.name || NO_NAME)}</is></c>`).join('') + '</row>';
  for (let r = a; r < b; r++) {
    const n = r - a + 2;
    let s = `<row r="${n}">`;
    const row = rows[r];
    for (let c = 0; c < row.length; c++) if (row[c] !== null) s += `<c r="${letters[c]}${n}"${cells[c](row[c])}</c>`;
    yield s + '</row>';
  }
  yield '</sheetData></worksheet>';
}

function columnLetters(i) {
  let s = '';
  for (let n = i + 1; n > 0; n = Math.floor((n - 1) / 26)) s = String.fromCharCode(65 + ((n - 1) % 26)) + s;
  return s;
}

// cellWriter returns what follows '<c r="A1"' for a value of a kind. What
// Excel cannot hold as a number or a date without loss is written as text.
function cellWriter(kind, stat) {
  const text = (v, style = 0) => {
    if (v.length > MAX_CELL) {
      stat.cell++;
      v = v.slice(0, MAX_CELL);
    }
    return `${style ? ` s="${style}"` : ''} t="inlineStr"><is>${inline(v)}</is>`;
  };
  const num = (v, style) => `${style ? ` s="${style}"` : ''}><v>${v}</v>`;
  switch (kind) {
    case 'number':
      return (v) => (NUMBER.test(v) && digits(v) <= 15 ? num(v) : text(v, TEXT));
    case 'bool':
      return (v) => num(v);
    case 'date':
    case 'datetime':
      return (v) => {
        const d = serial(v);
        return d === null ? text(v, TEXT) : num(d, kind === 'date' ? DATE : v.length > 19 ? DATETIME_MS : DATETIME);
      };
    case 'time':
      return (v) => num(dayPart(v), v.length > 8 ? TIME_MS : TIME);
    default:
      return (v) => text(v);
  }
}

// digits counts the significant digits of a number; Excel keeps 15.
function digits(v) {
  return v.replace(/E.*$/i, '').replace(/[-.]/g, '').replace(/^0+/, '').replace(v.includes('.') ? /0+$/ : /$^/, '').length;
}

// dayPart is hh:mm:ss.fffffff as a part of a day.
function dayPart(v) {
  return (+v.slice(0, 2) * 3600 + +v.slice(3, 5) * 60 + +v.slice(6)) / 86400;
}

// serial gives the number Excel keeps for a date, or null before March
// 1900: Excel starts in 1900 and has a February 29 in that year.
function serial(v) {
  const day = Date.UTC(+v.slice(0, 4), +v.slice(5, 7) - 1, +v.slice(8, 10)) / 86400000 + 25569;
  if (!(day >= 61) || v.slice(0, 4) < '1900') return null;
  return v.length > 10 ? day + dayPart(v.slice(11)) : day;
}

// inline writes the text of a cell. Characters XML does not allow have an
// escape of their own in Excel, _x0001_, and so has a text that looks so.
function inline(v) {
  if (/[&<>\r\u0000-\u0008\u000b\u000c\u000e-\u001f\ufffe\uffff]|_x[0-9a-f]{4}_/i.test(v)) {
    v = v.replace(/_(?=x[0-9a-f]{4}_)/gi, '_x005F_').replace(/\r\n?/g, '\n')
      .replace(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\ufffe\uffff]/g, (c) => `_x${c.charCodeAt(0).toString(16).toUpperCase().padStart(4, '0')}_`)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  }
  return `<t xml:space="preserve">${v}</t>`;
}
