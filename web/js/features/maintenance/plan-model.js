// What a maintenance plan says in words, and new parts of one. No DOM here.
export const repeats = [0, 5, 10, 15, 20, 30, 60, 120, 180, 240, 360, 480, 720];

// newId is a GUID. crypto.randomUUID is not there on a plain http page.
export function newId() {
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 15) | 64;
  b[8] = (b[8] & 63) | 128;
  return [...b].map((x, i) => ([4, 6, 8, 10].includes(i) ? '-' : '') + x.toString(16).padStart(2, '0')).join('');
}

export function newSubplan(plan, M) {
  const used = new Set(plan.subplans.map((s) => s.name.toLowerCase()));
  let n = 1;
  while (used.has(`${M.newSubplan} ${n}`.toLowerCase())) n++;
  return { name: `${M.newSubplan} ${n}`, enabled: true, goOn: true, schedule: withKind({}, 'daily'), steps: [] };
}

// withKind changes the kind of a schedule and keeps the time.
export function withKind(s, kind) {
  if (kind === 'manual' || kind === 'custom') return { kind };
  const x = { kind, every: 1, time: s.time || '02:00', repeat: s.repeat || 0, until: s.until || '' };
  if (kind === 'weekly') x.days = [0];
  if (kind === 'monthly') x.day = 1;
  return x;
}

export function scheduleText(s, M) {
  const T = M.text;
  if (!T[s.kind]) return M.kinds[s.kind] || '';
  const days = [1, 2, 3, 4, 5, 6, 0].filter((d) => s.days?.includes(d)).map((d) => M.days[d]).join(', ');
  const when = T[s.kind](s.every, s.kind === 'weekly' ? days : T.day(s.day || 0));
  return when + (s.repeat ? T.repeat(M.everyMinutes(s.repeat), s.time, s.until) : T.at(s.time));
}

export function stepText(step, M, sets, types) {
  const T = M.text;
  if (step.kind === 'sql') return `${step.sql.database}: ${step.sql.text.trim().split('\n')[0].slice(0, 100)}`;
  const o = step[step.kind], { mode, names = [] } = step.databases;
  const list = names.join(', ') || T.none;
  const out = [mode === 'list' ? list : mode === 'except' ? T.except(list) : sets[mode]];
  if (step.kind === 'backup') out.push(types[o.type], o.type === 'log' && o.fullFirst && T.fullFirst, o.copyOnly && T.copyOnly, o.certificate && T.encrypted, o.folder);
  if (step.kind === 'indexes') out.push(o.reorganize && T.reorganize(o.reorganize), o.rebuild && T.rebuild(o.rebuild), o.statistics && T.statistics);
  if (step.kind === 'cleanup') out.push(o.fileDays && T.keep(o.fileDays), o.logHours && T.keepLogs(o.logHours), o.backupDays && T.history(o.backupDays), o.jobDays && T.jobs(o.jobDays), o.dryRun && T.dryRun);
  return out.filter(Boolean).join(' · ');
}
