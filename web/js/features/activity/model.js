// The arithmetic of Activity Monitor, without the page: rates between two
// snapshots and the tree of blocked sessions.

// grown is how much a counter grew. After a restart of the server, or when
// statistics are cleared, it is smaller than before and counts from zero.
const grown = (now, before) => (now >= before ? now - before : now);

// restarted: the clock of the server went back.
export const restarted = (now, before) => !before || now.time <= before.time;

// loadRates are the values of the overview between two snapshots, or null.
export function loadRates(now, before) {
  if (restarted(now, before)) return null;
  const secs = (now.time - before.time) / 1000;
  const bytes = fileRates(now, before).reduce((sum, f) => sum + f.readRate + f.writeRate, 0);
  return {
    cpu: Math.min(100, grown(now.load.cpuMs, before.load.cpuMs) / (secs * 10 * Math.max(1, now.load.cpus))),
    waiting: now.load.waiting,
    io: bytes / 1048576,
    requests: grown(now.load.requests, before.load.requests) / secs,
  };
}

// waitRates lists the waits since the snapshot before; without one, since
// the start of the server. The largest is first.
export function waitRates(now, before) {
  const old = restarted(now, before) ? new Map() : new Map(before.waits.map((w) => [w.type, w]));
  const list = [];
  for (const w of now.waits) {
    const o = old.get(w.type) || { tasks: 0, waitMs: 0, signalMs: 0 };
    const x = { type: w.type, tasks: grown(w.tasks, o.tasks), waitMs: grown(w.waitMs, o.waitMs), signalMs: grown(w.signalMs, o.signalMs) };
    if (x.tasks || x.waitMs) list.push(x);
  }
  const total = list.reduce((sum, x) => sum + x.waitMs, 0);
  for (const x of list) {
    x.share = total ? 100 * x.waitMs / total : 0;
    x.average = x.tasks ? x.waitMs / x.tasks : 0;
  }
  return list.sort((a, b) => b.waitMs - a.waitMs);
}

// fileRates gives the I/O of each file per second, and how long one read or
// write took on average (null when there was none).
export function fileRates(now, before) {
  const key = (f) => f.database + '/' + f.id; // not every file has a name
  const fresh = restarted(now, before);
  const old = fresh ? new Map() : new Map(before.files.map((f) => [key(f), f]));
  const secs = fresh ? now.time / 1000 : (now.time - before.time) / 1000; // the clock starts with the machine
  return now.files.map((f) => {
    const o = old.get(key(f)) || (fresh ? {} : f); // a file that was just added has no rate yet
    const d = (k) => grown(f[k], o[k] || 0);
    const reads = d('reads'), writes = d('writes');
    return {
      ...f, readRate: d('readBytes') / secs, writeRate: d('writeBytes') / secs,
      readMs: reads ? d('readStallMs') / reads : null, writeMs: writes ? d('writeStallMs') / writes : null,
    };
  });
}

// blockTree lists the sessions that block or are blocked, each under the one
// it waits for: { s, id, depth, victims }, where victims counts everybody
// below. s is undefined when the blocker is not in the list (a negative id
// is not a session). Sessions that wait for each other are listed too.
export function blockTree(sessions) {
  const byId = new Map(sessions.map((s) => [s.id, s]));
  const waiting = new Map(); // blocker -> sessions
  for (const s of sessions) {
    if (!s.blockedBy) continue;
    if (!waiting.has(s.blockedBy)) waiting.set(s.blockedBy, []);
    waiting.get(s.blockedBy).push(s);
  }
  const out = [], seen = new Set();
  const add = (id, depth) => {
    if (seen.has(id)) return 0;
    seen.add(id);
    const row = { s: byId.get(id), id, depth, victims: 0 };
    out.push(row);
    for (const v of (waiting.get(id) || []).sort((a, b) => b.waitMs - a.waitMs)) row.victims += add(v.id, depth + 1);
    return row.victims + 1;
  };
  const heads = [...waiting.keys()].filter((id) => !byId.get(id)?.blockedBy);
  const groups = heads.map((id) => { const at = out.length; add(id, 0); return out.splice(at); });
  for (const id of waiting.keys()) if (!seen.has(id)) { const at = out.length; add(id, 0); groups.push(out.splice(at)); } // a cycle
  return groups.sort((a, b) => b[0].victims - a[0].victims).flat();
}

// duration is a time for people: 850 ms, 12.3 s, 4:05, 3:20:07, 2 d 04:10.
export function duration(ms) {
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 60000) return `${(Math.floor(ms / 100) / 10).toFixed(1)} s`;
  const s = Math.floor(ms / 1000), p = (n) => String(n).padStart(2, '0');
  const d = Math.floor(s / 86400), hh = Math.floor(s / 3600) % 24, mm = Math.floor(s / 60) % 60;
  if (d) return `${d} d ${p(hh)}:${p(mm)}`;
  return hh ? `${hh}:${p(mm)}:${p(s % 60)}` : `${mm}:${p(s % 60)}`;
}
