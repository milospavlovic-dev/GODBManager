import { h } from '../../core/dom.js';
import { t } from '../../i18n/en.js';
import { checkBox, taskDialog } from './dialog.js';

// cleanupDialog is Clean Up. See taskDialog for where.
export function cleanupDialog(where) {
  const C = t.mt.cleanup;
  const number = (id, value) => h('input', { type: 'number', id, min: '0', max: '36500', value: String(value) });
  const fileDays = number('mt-files', 28), logHours = number('mt-logs', 0), backupDays = number('mt-backup-days', 90), jobDays = number('mt-job-days', 90);
  const folder = h('input', { type: 'text', id: 'mt-folder', spellcheck: 'false', autocomplete: 'off' });
  // On at first: the user sees what it does before it deletes anything. A
  // plan that only shows would let the disk fill up.
  const dryRun = checkBox(...C.dryRun, !where.step);
  const n = (input) => Number(input.value) || 0;
  const row = (text, control, title = '') => [h('label', { for: control.id, text, title }), control];
  taskDialog(where, {
    kind: 'cleanup', title: C.title, text: C.text,
    nodes: [...row(C.fileDays, fileDays, C.fileDaysTitle), ...row(C.logHours, logHours, C.logHoursTitle), ...row(C.folder, folder, C.folderTitle),
      ...row(C.backupDays, backupDays, C.backupDaysTitle), ...row(C.jobDays, jobDays, C.jobDaysTitle), dryRun.label],
    options: () => ({ fileDays: n(fileDays), logHours: n(logHours), folder: folder.value, backupDays: n(backupDays), jobDays: n(jobDays), dryRun: dryRun.on }),
    fill(x) {
      fileDays.value = x.fileDays; logHours.value = x.logHours || 0; folder.value = x.folder; backupDays.value = x.backupDays; jobDays.value = x.jobDays; dryRun.box.checked = x.dryRun;
    },
    rules() { folder.disabled = !n(fileDays) && !n(logHours); },
    job: () => (dryRun.on ? `${C.title} (${C.only})` : C.title),
    async load() {
      const x = await where.call('task.backup-info', {});
      if (!folder.value) folder.value = x.folder;
    },
  });
}
