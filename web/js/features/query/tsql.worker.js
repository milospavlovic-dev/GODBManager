// The T-SQL worker (ADR-0008): syntax coloring and IntelliSense. It runs
// the Go lexer and analyzer compiled to WebAssembly (cmd/tsqlwasm) off the
// main thread.
//
// in:  { op: 'color', key, rev, text }
//      { op: 'complete', key, rev, text, pos, server, database }
//      { op: 'signature' | 'hover', key, rev, text, pos, server, database }
//      { op: 'pair', key, rev, text, pos }   what belongs to the parenthesis, BEGIN or CASE there
//      { op: 'upper', key, text, end }   is the word that ends there T-SQL
//      { op: 'names', server, what, database, data }   what the server sent
// out: { op: 'color', key, rev, spans: Uint32Array [start, end, class, ...] }
//      { op: 'complete', key, rev, result }
//      { op: 'signature' | 'hover', key, rev, result }
//      { op: 'pair', key, rev, pair }    [start, end, start, end], [start, end] of one that is alone, or null
//      { op: 'upper', key, start, word } only when it is
//      { unavailable: true } when the WASM could not be loaded, or broke.
// Offsets are UTF-16.
'use strict';

const names = [];          // in order; every one counts
const upper = [];          // in order too: words are written one after another
const complete = new Map(); // key -> latest request; older ones are dropped
const hints = new Map();    // the same, for signature and hover
const pair = new Map();
const color = new Map();
let busy = false;
let colored = true;

const ready = (async () => {
  importScripts('../../../wasm/wasm_exec.js');
  const go = new Go();
  const res = await fetch('../../../wasm/tsql.wasm');
  if (!res.ok) throw new Error('tsql.wasm: HTTP ' + res.status);
  const { instance } = await WebAssembly.instantiateStreaming(res, go.importObject);
  go.run(instance);
})();

self.onmessage = (e) => {
  const m = e.data;
  if (m.op === 'names') names.push(m);
  else if (m.op === 'upper') upper.push(m);
  else if (m.op === 'signature' || m.op === 'hover') hints.set(m.op + m.key, m);
  else if (m.op === 'pair') pair.set(m.key, m);
  else (m.op === 'complete' ? complete : color).set(m.key, m);
  // A client that waits for an answer that never comes would hang.
  pump().catch((err) => { console.error(err); self.postMessage({ unavailable: true }); self.close(); });
};

function take(map) {
  const [key, m] = map.entries().next().value;
  map.delete(key);
  return m;
}

async function pump() {
  if (busy) return;
  busy = true;
  try {
    await ready;
  } catch {
    self.postMessage({ unavailable: true });
    self.close();
    return;
  }
  while (names.length || upper.length || complete.size || hints.size || pair.size || color.size) {
    // Let messages on their way in come first: they replace older requests,
    // and a completion does not wait for the colors of the same key.
    await new Promise((r) => { const c = new MessageChannel(); c.port1.onmessage = r; c.port2.postMessage(0); });
    if (names.length) {
      const m = names.shift();
      const err = self.tsqlNames(m.server, m.what, m.database, JSON.stringify(m.data));
      if (err) console.warn('IntelliSense names:', err);
    } else if (complete.size) { // the user waits for this one
      const m = take(complete);
      const out = self.tsqlComplete(m.text, m.pos, m.server, m.database);
      self.postMessage({ op: 'complete', key: m.key, rev: m.rev, result: out && JSON.parse(out) });
    } else if (upper.length) {
      const m = upper.shift();
      const r = self.tsqlUpper(m.text, m.end);
      if (r) self.postMessage({ op: 'upper', key: m.key, start: r[0], word: r[1] });
    } else if (pair.size) {
      const m = take(pair);
      self.postMessage({ op: 'pair', key: m.key, rev: m.rev, pair: self.tsqlPair(m.text, m.pos) });
    } else if (color.size && (colored || !hints.size)) {
      colored = false;
      const m = take(color);
      const spans = self.tsqlHighlight(m.text);
      if (spans) self.postMessage({ op: 'color', key: m.key, rev: m.rev, spans }, [spans.buffer]);
    } else {
      colored = true; // the text and its hint take turns
      const m = take(hints);
      const out = (m.op === 'hover' ? self.tsqlHover : self.tsqlSignature)(m.text, m.pos, m.server, m.database);
      self.postMessage({ op: m.op, key: m.key, rev: m.rev, result: out && JSON.parse(out) });
    }
  }
  busy = false;
}
