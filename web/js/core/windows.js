// Every window of the application keeps its own tabs. They are in
// localStorage, so they come back after the browser was closed or crashed;
// the id of the window is in sessionStorage, which lives through a reload.
// A window holds a lock while it is open, so a new one can tell the tabs of
// closed windows, which it takes over, from those another window still has.

const ID = 'godbm.window';
const PREFIX = 'godbm.window.';
const SHARED = 'godbm.tabs'; // before every window had its own

const read = (key) => { try { return JSON.parse(localStorage.getItem(key)); } catch { return null; } };
const isBlank = (tb) => !tb.file && !tb.text?.trim();

// hold takes the lock of a window until the page is gone.
function hold(id) {
  return new Promise((resolve) => {
    navigator.locks.request(PREFIX + id, { ifAvailable: true }, (lock) => {
      resolve(!!lock);
      return lock ? new Promise(() => {}) : undefined;
    }).catch(() => resolve(false));
  });
}

// claimWindow gives { key, saved, isNew }: where this window keeps its tabs,
// and those it starts with.
export async function claimWindow() {
  if (!navigator.locks) return { key: SHARED, saved: read(SHARED), isNew: false };
  let id = sessionStorage.getItem(ID);
  // A duplicate of a browser tab has the id of the original.
  if (id && await hold(id)) {
    const saved = read(PREFIX + id);
    if (saved) return { key: PREFIX + id, saved, isNew: false };
  } else {
    id = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
    await hold(id);
    sessionStorage.setItem(ID, id);
  }
  const key = PREFIX + id;
  const saved = await navigator.locks.request('godbm.adopt', async () => {
    const { held } = await navigator.locks.query();
    const open = new Set(held.map((l) => l.name));
    const keys = Object.keys(localStorage).filter((k) => k === SHARED || k.startsWith(PREFIX) && !open.has(k));
    const lists = keys.map(read).filter((s) => s?.tabs?.length || s?.last);
    let out = null;
    if (lists.length) {
      const all = lists.flatMap((s) => s.tabs || []);
      const tabs = all.filter((tb) => !isBlank(tb));
      const recent = lists.reduce((a, b) => ((b.at || 0) > (a.at || 0) ? b : a));
      // Blank tabs are not worth bringing back, only their connection is.
      out = { active: recent.active, tabs, last: recent.last || recent.tabs.find((tb) => tb.id === recent.active)?.profile };
      const used = new Set();
      for (const tb of tabs) { while (used.has(tb.n)) tb.n++; used.add(tb.n); }
    }
    for (const k of keys) localStorage.removeItem(k);
    if (out) localStorage.setItem(key, JSON.stringify(out));
    return out;
  });
  return { key, saved, isNew: true };
}
