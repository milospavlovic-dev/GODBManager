import test from 'node:test';
import assert from 'node:assert/strict';
import { newId, newSubplan, scheduleText, stepText, withKind } from '../js/features/maintenance/plan-model.js';
import { t } from '../js/i18n/en.js';

test('ids and names of new parts', () => {
  assert.match(newId(), /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  const plan = { subplans: [{ name: 'subplan 1' }] };
  assert.equal(newSubplan(plan, t.mp).name, 'Subplan 2');
});

test('a schedule in words', () => {
  const say = (s) => scheduleText(s, t.mp);
  assert.equal(say(withKind({}, 'daily')), 'Every day at 02:00');
  assert.equal(say({ kind: 'weekly', every: 1, days: [0, 1, 5], time: '01:30' }), 'Every Mon, Fri, Sun at 01:30');
  assert.equal(say({ kind: 'monthly', every: 1, time: '03:00' }), 'Monthly, the last day at 03:00');
  assert.equal(say({ kind: 'daily', every: 1, time: '06:00', repeat: 15, until: '22:00' }), 'Every day, every 15 min from 06:00 to 22:00');
  assert.equal(say({ kind: 'manual' }), 'No schedule, only by hand');
  assert.equal(withKind({ time: '05:00' }, 'weekly').time, '05:00');
});

test('a step in words', () => {
  const say = (s) => stepText(s, t.mp, t.mt.sets, t.mt.backup.types);
  assert.equal(say({ kind: 'backup', databases: { mode: 'user' }, backup: { type: 'log', folder: '/b' } }), 'All user databases · Transaction log · /b');
  assert.equal(say({ kind: 'checkdb', databases: { mode: 'except', names: ['a', 'b'] }, checkdb: {} }), 'All user databases except a, b');
  assert.equal(say({ kind: 'cleanup', databases: { mode: 'user' }, cleanup: { fileDays: 5, logHours: 24, dryRun: true } }), 'All user databases · full and differential 5 days · log 24 hours · only shows, deletes nothing');
  assert.equal(say({ kind: 'sql', sql: { database: 'x', text: '\nEXEC p\nEXEC q' } }), 'x: EXEC p');
});
