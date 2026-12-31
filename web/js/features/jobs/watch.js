import { api } from '../../core/api.js';
import { t } from '../../i18n/en.js';

// JobWatch follows the background jobs of this user (ADR-0019 §2): often
// while one runs, now and then otherwise, because another window can start
// one. The server keeps the list, so a reload loses nothing.
class JobWatch {
  constructor() {
    this.jobs = [];
    this.error = '';
    this.shift = 0;          // the server's clock minus the browser's, ms
    this.unseen = '';        // how the last job ended that nobody has looked at
    this.watchers = new Set();
    this.agents = () => [];  // the servers whose own job scheduler to ask: { profile, server, call }
    this.known = null;       // id -> state
    this.timer = 0;
  }

  on(fn) { this.watchers.add(fn); return () => this.watchers.delete(fn); }
  get running() { return this.jobs.filter((j) => j.state === 'queued' || j.state === 'running'); }
  seen() { if (this.unseen) { this.unseen = ''; this.tell(); } }
  tell() { for (const fn of this.watchers) fn(); }

  async poll() {
    if (this.asking) { this.again = true; return; }
    this.asking = true;
    clearTimeout(this.timer);
    try {
      const [{ jobs: own, now }, ...lists] = await Promise.all([api('GET', '/api/jobs'), ...this.agents().map((a) => this.ofAgent(a))]);
      this.shift = Date.parse(now) - Date.now();
      // Two connections to one server give the same jobs.
      const byId = new Map([...lists.flat(), ...own].map((j) => [j.id, j]));
      const jobs = this.jobs = [...byId.values()].sort((a, b) => Date.parse(b.created) - Date.parse(a.created));
      this.error = '';
      if (this.known) {
        for (const j of jobs) {
          const before = this.known.get(j.id);
          // A failure stays marked when a later job goes well.
          if ((before === 'queued' || before === 'running') && j.ended && j.state !== 'cancelled' && this.unseen !== 'failed') this.unseen = j.state === 'ok' ? 'ok' : 'failed';
        }
      }
      this.known = new Map(jobs.map((j) => [j.id, j.state]));
    } catch (e) { this.error = e.message; }
    this.asking = false;
    this.tell();
    if (this.again) { this.again = false; this.poll(); return; }
    this.timer = setTimeout(() => this.poll(), this.running.length && !this.error ? 1000 : 30000);
  }

  // ofAgent lists the jobs of a server's scheduler. A server that does not
  // answer keeps what it had: its jobs go on without us.
  async ofAgent(a) {
    try { return (await a.call('task.agent-list', {})).map((j) => ({ ...j, agent: true, profile: a.profile, server: a.server })); }
    catch { return this.jobs.filter((j) => j.agent && j.profile === a.profile); }
  }

  // Operations on a job, wherever it runs.
  read(j) { return j.agent ? this.agentCall(j, 'get').then((x) => ({ ...j, ...x })) : api('GET', '/api/jobs/' + j.id); }
  stop(j) { return j.agent ? this.agentCall(j, 'stop') : api('POST', `/api/jobs/${j.id}/cancel`); }
  remove(j) { return this.agentCall(j, 'delete'); }
  agentCall(j, what) {
    const a = this.agents().find((x) => x.profile === j.profile);
    return a ? a.call('task.agent-' + what, { id: j.id }) : Promise.reject(new Error(t.jobNoServer(j.server)));
  }

  // elapsed is how long a job runs or ran, or null before it starts and when
  // its end is not known, as after a crash.
  elapsed(j) { return j.started && (j.ended || j.state === 'running') ? Math.max(0, (j.ended ? Date.parse(j.ended) : Date.now() + this.shift) - Date.parse(j.started)) : null; }
}

export const jobWatch = new JobWatch();
