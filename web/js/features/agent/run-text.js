import { t } from '../../i18n/en.js';

// duration says seconds as the history of a job shows them.
export function duration(s) {
  if (s < 60) return `${s} s`;
  const m = Math.floor(s / 60);
  return m < 60 ? `${m} min ${s % 60} s` : `${Math.floor(m / 60)} h ${m % 60} min`;
}

// stopNote is added to the question before a job is stopped. A restore that
// replaces a database cannot put it back when it is stopped.
export function stopNote(title) {
  const m = /^(?:GODBManager: )?Restore Database: (.+)$/.exec(title);
  if (!m) return '';
  const name = m[1].replace(title.startsWith('GODBManager: ') ? / [0-9a-f]{8}$/ : /$^/, '');
  return t.job.stopRestore(name, `[${name.replaceAll(']', ']]')}]`);
}
