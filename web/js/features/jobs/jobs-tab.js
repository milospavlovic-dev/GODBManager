import { h } from '../../core/dom.js';
import { copyText } from '../../core/clipboard.js';
import { t } from '../../i18n/en.js';
import { duration } from '../activity/model.js';
import { LiveTable } from '../activity/table.js';
import { jobWatch } from './watch.js';
import { sure } from '../../ui/sure.js';
import { stopNote } from '../agent/run-text.js';
import { splitter } from '../../ui/splitter.js';

const p = (n) => String(n).padStart(2, '0');
const stamp = (s) => { const d = new Date(s); return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`; };
const live = (j) => j.state === 'queued' || j.state === 'running';
const clock = (s) => stamp(s).slice(11);

// JobsTab lists the background jobs of all servers, with the messages of
// the selected one.
export class JobsTab {
  constructor({ id, onChange, onScript }) {
    Object.assign(this, { id, onChange, onScript });
    this.kind = 'jobs';
    this.profile = null;
    this.session = null;
    this.running = false;
    this.totalRows = 0;
    this.caps = null;
    this.status = { text: '', kind: '' };
    const col = (name, get, more = {}) => ({ name, get, ...more });
    this.table = new LiveTable([
      col(t.jobState, (j) => t.jobStates[j.state] || j.state, { cls: (j) => 'job-' + j.state }),
      col(t.jobTitle, (j) => j.title), col(t.jobServer, (j) => j.server || ''),
      col(t.jobBy, (j) => (j.agent ? t.jobByAgent : t.jobByUs), { title: t.jobByTitle }),
      col(t.jobStarted, (j) => stamp(j.started || j.created)),
      col(t.jobElapsed, (j) => jobWatch.elapsed(j) ?? -1, { num: true, show: (v) => (v < 0 ? '' : duration(v)) }),
      col(t.jobNow, (j) => (!live(j) ? j.error || '' : [j.phase || (j.agent && j.state === 'running' ? t.jobByAgentNow : ''), j.percent ? `${j.percent}%` : ''].filter(Boolean).join(' · ')), { wide: true }),
    ], { label: t.jobs, key: (j) => j.id, sort: { c: 4, down: true }, empty: t.jobNone, onSelect: (j) => this.open(j) });
    this.detail = h('div', { class: 'job-detail', hidden: true });
    const body = h('div', { class: 'am-body' }, this.table.el);
    this.split = splitter({ pane: this.detail, other: body, key: 'godbm.split.jobs', label: t.splitter });
    this.split.hidden = true;
    this.el = h('div', { class: 'workspace activity-ws' }, body, this.split, this.detail);
    this.off = jobWatch.on(() => this.update());
    this.update();
    const first = jobWatch.running[0] || jobWatch.jobs[0];
    if (first) this.table.select(first);
  }

  get title() { return t.jobs; }
  get label() { return t.jobs; }
  // The color is that of the server whose job is selected.
  get envProfile() { return this.job?.profile; }
  get canPlan() { return false; }
  elapsedMs() { return 0; }
  focus() { this.table.el.focus({ preventScroll: true }); this.look(); }
  execute() {}
  cancel() {}
  toggleResults() {}
  toggleActualPlan() {}
  lost() {}
  close() { this.closed = true; this.off(); }

  // look: the user sees the list now, so the mark on the button can go.
  look() { if (this.el.classList.contains('active') && !document.hidden) jobWatch.seen(); }

  update() {
    this.look();
    this.table.set(jobWatch.jobs);
    this.totalRows = jobWatch.jobs.length;
    const n = jobWatch.running.length;
    this.status = jobWatch.error ? { text: jobWatch.error, kind: 'error' } : { text: n ? t.jobRunning(n) : t.jobIdle, kind: '' };
    this.onChange(this, 'status');
    // The job of a plan keeps its id: another start is another run, with
    // messages of its own.
    const now = this.job && jobWatch.jobs.find((j) => j.id === this.job.id);
    if (now?.started && this.started && now.started !== this.started) { this.open(now); return; }
    if (now?.started) this.started = now.started;
    // Read the selected job again while it runs, and once after it ended.
    if (this.job && live(this.job)) this.read(this.job);
  }

  // show selects a job that was just started.
  async show(id) {
    await jobWatch.poll();
    const j = jobWatch.jobs.find((x) => x.id === id);
    if (j) this.table.select(j);
  }

  open(j) {
    this.job = j;
    this.started = j?.started;
    this.lines = 0;
    this.detail.hidden = this.split.hidden = !j;
    this.onChange(this, 'status');
    if (!j) return;
    this.log = h('div', { class: 'job-log', tabindex: '0', role: 'log', 'aria-label': t.messages });
    this.info = h('span', { class: 'muted' });
    this.bar = h('progress', { max: '100', 'aria-label': t.jobProgress });
    this.btnStop = h('button', { text: t.jobStop, onclick: async () => {
      if (!await sure('stop', t.jobConfirmStop(j.title) + stopNote(j.title))) return;
      this.btnStop.disabled = true;
      this.info.textContent = t.jobStopping;
      try { await jobWatch.stop(j); } catch (e) { this.info.textContent = e.message; }
      jobWatch.poll();
    } });
    this.btnDelete = h('button', { text: t.jobDelete, title: t.jobDeleteTitle, hidden: true, onclick: async () => {
      if (!await sure('delete', t.jobConfirmDelete(j.title))) return;
      try { await jobWatch.remove(j); this.table.select(null); } catch (e) { this.info.textContent = e.message; }
      jobWatch.poll();
    } });
    this.detail.replaceChildren(h('div', { class: 'am-detail-head' }, h('strong', { text: j.title }), this.info, this.bar, h('span', { class: 'spacer' }), this.btnStop, this.btnDelete,
      h('button', { text: t.scriptToWindow, onclick: () => this.whole && this.onScript(this.whole.profile, this.whole.script) }),
      h('button', { text: t.jobCopyLog, onclick: () => this.whole && copyText((this.whole.log || []).map((l) => (l.time ? stamp(l.time) + '  ' : '') + l.text).join('\n')).catch(() => {}) })), this.log);
    this.read(j);
  }

  async read({ id }) {
    let j;
    try { j = await jobWatch.read(this.job); } catch (e) { if (this.job?.id === id) this.info.textContent = e.message; return; }
    if (this.closed || this.job?.id !== id) return;
    this.job = this.whole = j;
    this.btnStop.hidden = this.bar.hidden = !live(j);
    this.btnDelete.hidden = !j.agent || live(j);
    if (j.percent) this.bar.value = j.percent; else this.bar.removeAttribute('value');
    const ms = jobWatch.elapsed(j);
    this.info.textContent = [t.jobStates[j.state], ms !== null && duration(ms), live(j) && j.percent && `${j.percent}%`].filter(Boolean).join(' · ');
    const atEnd = this.log.scrollTop + this.log.clientHeight >= this.log.scrollHeight - 8;
    const log = j.log || [];
    this.log.querySelector('.job-end')?.remove();
    this.log.append(...log.slice(this.lines).map((l) => h('div', { class: l.error ? 'job-error' : null }, l.time ? h('span', { class: 'muted', text: clock(l.time) + '  ' }) : null, l.text)));
    this.lines = log.length;
    const end = [j.agent && live(j) && t.jobAgentLog, j.cut && t.jobCut(j.cut), !live(j) && j.state !== 'ok' && (j.error || t.jobStates[j.state])].filter(Boolean).join('\n');
    if (end) this.log.append(h('div', { class: 'job-end' + (live(j) ? ' muted' : ''), text: end }));
    if (atEnd) this.log.scrollTop = this.log.scrollHeight;
  }
}
