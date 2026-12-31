import test from 'node:test';
import assert from 'node:assert/strict';
import { duration, stopNote } from '../js/features/agent/run-text.js';

test('how long a job ran', () => {
  assert.deepEqual([0, 59, 60, 3599, 3723].map(duration), ['0 s', '59 s', '1 min 0 s', '59 min 59 s', '1 h 2 min']);
});

test('stopping a restore says how to bring the database back', () => {
  assert.equal(stopNote('Backup plan.Hourly log'), '');
  assert.match(stopNote('GODBManager: Restore Database: a]b 0123abcd'), /RESTORE DATABASE \[a\]\]b\] WITH/);
  assert.match(stopNote('Restore Database: x 0123abcd'), /\[x 0123abcd\]/);
});
