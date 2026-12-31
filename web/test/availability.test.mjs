import assert from 'node:assert/strict';
import { test } from 'node:test';
import { aboutTime, kb, notRead, stuckOnes } from '../js/features/availability/model.js';

test('sizes and times of the availability dashboard', () => {
  assert.deepEqual([0, 1023, 2048, 3 * 1024 * 1024].map(kb), ['0 KB', '1023 KB', '2.0 MB', '3.0 GB']);
  assert.deepEqual([5, 59400, 61000, 3660000, 90000000].map(aboutTime), ['< 1 s', '59 s', '1 min 1 s', '1 h 1 min', '1 d 1 h']);
});

test('a server is stuck only after a while, and starts over when it was fine', () => {
  const since = new Map(), b = (stuck) => [{ name: 'a', stuck: false }, { name: 'b', stuck }];
  assert.deepEqual(stuckOnes(since, b(true), 1000), []);
  assert.deepEqual(stuckOnes(since, b(true), 30999), []);
  assert.deepEqual(stuckOnes(since, b(true), 31000), ['b']);
  assert.deepEqual(stuckOnes(since, b(false), 32000), []);
  assert.deepEqual(stuckOnes(since, b(true), 40000), []);
});

test('the servers whose error log was not read', () => {
  const replicas = [{ name: 'WINSQL01' }, { name: 'WINSQL02' }];
  assert.deepEqual(notRead(replicas, ['winsql01']), ['WINSQL02']);
  assert.deepEqual(notRead(replicas, ['WINSQL01', 'WINSQL02']), []);
});
