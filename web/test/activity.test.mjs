// make test-web
import test from 'node:test';
import assert from 'node:assert/strict';
import { blockTree, duration, fileRates, loadRates, waitRates } from '../js/features/activity/model.js';

const s = (id, blockedBy = 0, waitMs = 0) => ({ id, blockedBy, waitMs });
const shape = (list) => blockTree(list).map((r) => `${'.'.repeat(r.depth)}${r.id}:${r.victims}`).join(' ');

test('blocking tree', () => {
  assert.equal(shape([s(51), s(52)]), '');
  assert.equal(shape([s(51), s(52, 51, 5), s(53, 52, 3), s(54, 51, 9), s(60), s(61, 60)]), '51:3 .54:0 .52:1 ..53:0 60:1 .61:0');
  assert.equal(shape([s(52, -2)]), '-2:1 .52:0'); // an orphaned distributed transaction
  assert.equal(shape([s(52, 99)]), '99:1 .52:0'); // the blocker has just ended
  assert.equal(shape([s(51, 52), s(52, 51), s(53, 51)]), '52:2 .51:1 ..53:0'); // before the deadlock is found
});

const snap = (time, x) => ({ time, load: { cpus: 2, cpuMs: x * 1000, waiting: 3, requests: x * 100 },
  waits: [{ type: 'A', tasks: x, waitMs: x * 10, signalMs: x }, { type: 'B', tasks: 5, waitMs: 5, signalMs: 0 }],
  files: [{ database: 'd', path: 'p', name: 'n', reads: x, readBytes: x * 1048576, readStallMs: x * 4, writes: 0, writeBytes: 0, writeStallMs: 0 }] });

test('rates', () => {
  assert.deepEqual(loadRates(snap(12000, 2), snap(10000, 1)), { cpu: 25, waiting: 3, io: 0.5, requests: 50 });
  assert.equal(loadRates(snap(12000, 2), null), null);
  assert.equal(loadRates(snap(100, 2), snap(10000, 1)), null); // restarted
  const [f] = fileRates(snap(12000, 2), snap(10000, 1));
  assert.equal(f.readMs, 4);
  assert.equal(f.writeMs, null);
});

test('files without a name are told apart', () => {
  const at = (time, a, b) => ({ time, files: [[1, a], [2, b]].map(([id, n]) => ({ id, database: 'model_msdb', path: '', name: '', reads: 1, readBytes: n, readStallMs: 0, writes: 0, writeBytes: 0, writeStallMs: 0 })) });
  assert.deepEqual(fileRates(at(2000, 900, 100), at(1000, 900, 100)).map((f) => f.readRate), [0, 0]);
});

test('waits', () => {
  const d = waitRates(snap(12000, 3), snap(10000, 1));
  assert.deepEqual(d, [{ type: 'A', tasks: 2, waitMs: 20, signalMs: 2, share: 100, average: 10 }]);
  assert.equal(waitRates(snap(12000, 3), null).length, 2);
  // DBCC SQLPERF('sys.dm_os_wait_stats', CLEAR)
  assert.equal(waitRates(snap(12000, 1), snap(10000, 3))[0].waitMs, 10);
});

test('duration', () => {
  assert.deepEqual([850, 12345, 59990, 245000, 12007000, 187800000].map(duration), ['850 ms', '12.3 s', '59.9 s', '4:05', '3:20:07', '2 d 04:10']);
});
