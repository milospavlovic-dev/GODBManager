import { t } from '../../i18n/en.js';
import { saveBlob } from '../../core/save.js';
import { sure } from '../../ui/sure.js';

// Opening and saving of .sql files, and opening of plans (.sqlplan). Over HTTPS and on this computer the
// browser lets a page write to the chosen file (File System Access API);
// elsewhere, and in browsers without it, Save is a download.
//
// A file is { name, handle, encoding, crlf, modified }.

const MAX = 64 << 20;
const TYPES = [{ description: 'SQL', accept: { 'application/sql': ['.sql'], 'text/plain': ['.txt'] } }];
const OPEN_TYPES = [{ description: 'SQL, execution plans', accept: { ...TYPES[0].accept, 'application/xml': ['.sqlplan'] } }, ...TYPES];
const cancelled = (e) => e.name === 'AbortError';

// decode reads what SSMS and other editors write: UTF-8, UTF-16 and, when it
// is neither, the Windows code page.
export function decode(bytes) {
  const is = (...b) => b.every((x, i) => bytes[i] === x);
  if (is(0xef, 0xbb, 0xbf)) return { text: new TextDecoder('utf-8').decode(bytes), encoding: 'utf-8-bom' };
  if (is(0xff, 0xfe)) return { text: new TextDecoder('utf-16le').decode(bytes), encoding: 'utf-16le' };
  if (is(0xfe, 0xff)) return { text: new TextDecoder('utf-16be').decode(bytes), encoding: 'utf-16le' };
  try {
    return { text: new TextDecoder('utf-8', { fatal: true }).decode(bytes), encoding: 'utf-8' };
  } catch {
    return { text: new TextDecoder('windows-1250').decode(bytes), encoding: 'utf-8-bom', ansi: true };
  }
}

export function encode(text, { encoding, crlf }) {
  if (crlf) text = text.replace(/\n/g, '\r\n');
  if (encoding === 'utf-16le') {
    const out = new Uint16Array(text.length + 1);
    out[0] = 0xfeff;
    for (let i = 0; i < text.length; i++) out[i + 1] = text.charCodeAt(i);
    return new Blob([out]); // every machine a browser runs on is little-endian
  }
  return new Blob([encoding === 'utf-8' ? '' : '\ufeff', text], { type: 'application/sql' });
}

export async function readFile(file, handle = null) {
  if (file.size > MAX) throw new Error(t.fileTooBig(file.name));
  const { text, encoding, ansi } = decode(new Uint8Array(await file.arrayBuffer()));
  if (text.includes('\0')) throw new Error(t.fileBinary(file.name));
  return { text: text.replace(/\r\n?/g, '\n'), ansi, file: { name: file.name, handle, encoding, crlf: text.includes('\r\n'), modified: file.lastModified } };
}

// pickFiles asks for files and reads them: [{ text, file, ansi }].
export async function pickFiles() {
  if (window.showOpenFilePicker) {
    let handles;
    try { handles = await showOpenFilePicker({ multiple: true, types: OPEN_TYPES }); } catch (e) { if (cancelled(e)) return []; throw e; }
    return Promise.all(handles.map(async (x) => readFile(await x.getFile(), x)));
  }
  const input = Object.assign(document.createElement('input'), { type: 'file', multiple: true, accept: '.sql,.txt,.sqlplan' });
  const files = await new Promise((resolve) => {
    input.onchange = () => resolve([...input.files]);
    input.oncancel = () => resolve([]);
    input.click();
  });
  return Promise.all(files.map((f) => readFile(f)));
}

// droppedFiles reads the files of a drop event.
export async function droppedFiles(e) {
  const items = [...e.dataTransfer.items].filter((x) => x.kind === 'file');
  // Both must be asked for before the event ends.
  const list = items.map((x) => [x.getAsFile(), x.getAsFileSystemHandle?.()]);
  return Promise.all(list.filter(([f]) => f).map(async ([f, h]) => {
    const handle = await h;
    if (handle?.kind === 'directory') throw new Error(t.fileFolder);
    return readFile(f, handle || null);
  }));
}

// writeFile saves the text and returns the file, or null when the user gave
// up. ask chooses a new place.
export async function writeFile(text, file, suggested, ask = false) {
  const f = { encoding: 'utf-8-bom', crlf: /Win/.test(navigator.platform), ...file };
  if (!window.showSaveFilePicker) {
    f.name = file && !ask ? file.name : suggested;
    saveBlob(f.name, encode(text, f));
    return { ...f, handle: null };
  }
  let handle = ask ? null : f.handle;
  try {
    if (!handle) handle = await showSaveFilePicker({ suggestedName: file?.name || suggested, types: TYPES });
    else {
      let now = null;
      try { now = (await handle.getFile()).lastModified; } catch (e) { if (e.name !== 'NotFoundError') throw e; }
      if (now && f.modified && now !== f.modified && !await sure('overwrite', t.fileChanged(f.name))) return null;
    }
    const w = await handle.createWritable();
    try { await w.write(encode(text, f)); await w.close(); } catch (e) { await w.abort().catch(() => {}); throw e; }
  } catch (e) {
    if (cancelled(e)) return null;
    throw e;
  }
  return { ...f, name: handle.name, handle, modified: (await handle.getFile()).lastModified };
}
