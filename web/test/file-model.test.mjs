import test from 'node:test';
import assert from 'node:assert/strict';
import { shown, sizeText } from '../js/features/maintenance/file-model.js';

test('sizes', () => {
  assert.deepEqual([0, 1023, 1024, 1536, 209838080, 5e12].map(sizeText), ['0 B', '1023 B', '1.0 KB', '1.5 KB', '200 MB', '4.5 TB']);
});

test('folders are always listed, other files only when asked for', () => {
  const e = [{ name: 'old.d', folder: true }, { name: 'A.BAK' }, { name: 'l.trn' }, { name: 'master.mdf' }, { name: 'bak' }];
  assert.deepEqual(shown(e, false).map((x) => x.name), ['old.d', 'A.BAK', 'l.trn']);
  assert.equal(shown(e, true).length, 5);
});
