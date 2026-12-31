import { startWorker, workerFailed } from './worker.js';

// Names is the browser's part of the IntelliSense cache (ADR-0008 §3): it
// loads the names of one connection as they are needed, keeps them fresh,
// and hands them to the worker. All tabs of a connection share it.

const RETRY = 30000; // a failed load is not repeated sooner
const FRESH = 2000;  // an automatic check is not repeated sooner

const all = new Map(); // profile id -> Names

export function namesOf(profile) {
  let n = all.get(profile);
  if (!n) all.set(profile, n = new Names(profile));
  return n;
}

export class Names {
  constructor(profile) {
    this.profile = profile;
    this.dbs = new Map();     // lower-case name ('' = system objects) -> {name, version, error, failedAt, loading}
    this.list = null;         // databases, as JSON
    this.objects = new Map(); // "columns" or "info" + "/db/id" -> time of a failure, or 0 while loading
    this.infoAt = new Map();  // "db/id" -> when the details were read
    this.watchers = new Set();
    this.checked = 0;
  }

  // watch calls fn when something was loaded or failed; it returns the
  // function that stops it.
  watch(fn) { this.watchers.add(fn); return () => this.watchers.delete(fn); }
  changed() { for (const fn of [...this.watchers]) fn(); }

  tell(what, database, data) { startWorker()?.postMessage({ op: 'names', server: this.profile, what, database, data }); }

  // start loads what every tab needs. ask(call, db, data) is the tab's way
  // to the server and returns a promise.
  start(ask, db) {
    if (this.list === null) this.loadDatabases(ask);
    this.loadObjects(ask, '');
    if (db) this.loadObjects(ask, db, true);
  }

  async loadDatabases(ask) {
    if (this.loadingList) return;
    this.loadingList = true;
    try {
      const data = await ask('databases');
      const json = JSON.stringify(data);
      if (json !== this.list) { this.list = json; this.tell('databases', '', data); this.changed(); }
    } catch { this.listFailed = Date.now(); } finally { this.loadingList = false; }
  }

  // loadObjects reads the objects of a database, or with check asks only
  // whether they changed.
  async loadObjects(ask, name, check = false) {
    const key = name.toLowerCase();
    let d = this.dbs.get(key);
    if (!d) this.dbs.set(key, d = { name, version: '', error: '', failedAt: 0, loading: false });
    if (d.loading) { d.again = d.again || check; return; }
    if (d.version && !check) return;
    if (d.failedAt && Date.now() - d.failedAt < RETRY) return;
    d.loading = true;
    if (!d.version) this.changed();
    try {
      const r = await ask('objects', name, { have: d.version });
      d.error = ''; d.failedAt = 0;
      if (!r.same) {
        this.tell('objects', name, r);
        d.version = r.version;
        d.count = r.names?.length || 0;
        for (const k of [...this.objects.keys()]) if (k.startsWith('columns/' + key + '/') || k.startsWith('info/' + key + '/')) this.objects.delete(k);
      }
    } catch (e) {
      if (!e.gone) { d.error = e.message; d.failedAt = Date.now(); }
    } finally {
      d.loading = false;
      this.changed();
      if (d.again) { d.again = false; this.loadObjects(ask, name, true); }
    }
  }

  // loadDetails reads the columns or the info of objects.
  async loadDetails(ask, what, db, ids) {
    const prefix = `${what}/${db.toLowerCase()}/`;
    const want = ids.filter((id) => {
      const at = this.objects.get(prefix + id);
      return at === undefined || (at > 0 && Date.now() - at > RETRY);
    }).slice(0, 200);
    if (!want.length) return;
    want.forEach((id) => this.objects.set(prefix + id, 0));
    const d = this.dbs.get(db.toLowerCase());
    const version = d?.version;
    try {
      const data = await ask(what, db, { ids: want });
      if (what === 'info') want.forEach((id) => this.infoAt.set(`${db.toLowerCase()}/${id}`, Date.now()));
      want.forEach((id) => this.objects.delete(prefix + id));
      if (d?.version === version) this.tell(what, db, data); // else the list is newer; it will be asked again
    } catch (e) {
      want.forEach((id) => (e.gone ? this.objects.delete(prefix + id) : this.objects.set(prefix + id, Date.now())));
      if (e.gone) return;
    }
    this.changed();
  }

  // fulfil loads what the analyzer did not have. It returns whether
  // something is on its way; watchers hear when it arrives.
  fulfil(ask, need) {
    if (need.databases && this.list === null && !(Date.now() - this.listFailed < RETRY)) this.loadDatabases(ask);
    for (const db of need.objects || []) this.loadObjects(ask, db);
    for (const what of ['columns', 'info']) for (const c of need[what] || []) this.loadDetails(ask, what, c.db, c.ids);
    return this.loading();
  }

  // freshen reads the details of an object again when they are old: the
  // number of rows changes without a change of the object.
  freshen(ask, { db, id }) {
    const at = this.infoAt.get(`${db.toLowerCase()}/${id}`);
    if (!at || Date.now() - at < 30000) return false;
    this.loadDetails(ask, 'info', db, [id]);
    return this.loading();
  }

  loading() {
    if (this.loadingList && this.list === null) return true;
    for (const d of this.dbs.values()) if (d.loading && !d.version) return true;
    for (const at of this.objects.values()) if (at === 0) return true;
    return false;
  }

  // check finds changes made here or by others. force is for the moment
  // after a query, when a change is likely.
  check(ask, db, force = false) {
    if (!force && Date.now() - this.checked < FRESH) return;
    this.checked = Date.now();
    this.loadDatabases(ask);
    if (db) this.loadObjects(ask, db, true);
    if (force) for (const d of this.dbs.values()) if (d.name && d.version && d.name.toLowerCase() !== db?.toLowerCase()) this.loadObjects(ask, d.name, true);
  }

  // refresh forgets everything and reads it again (Ctrl+Shift+R).
  refresh(ask, db) {
    this.objects.clear();
    this.list = null;
    for (const [k, d] of this.dbs) {
      if (d.loading) { d.version = ''; d.again = true; } else this.dbs.delete(k);
    }
    this.start(ask, db);
  }

  // state is for the status bar: { kind: off | loading | ready | error }.
  state(db) {
    if (workerFailed()) return { kind: 'off' };
    const d = this.dbs.get((db || '').toLowerCase());
    if (d?.error) return { kind: 'error', text: d.error };
    if (!d || !d.version) return { kind: 'loading' };
    return { kind: 'ready', count: d.count };
  }
}
