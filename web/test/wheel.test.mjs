import test from 'node:test';
import assert from 'node:assert/strict';
import { nextTop, rowsOf } from '../js/features/explorer/wheel.js';

test('a notch is three rows, whatever the browser calls it', () => {
  for (const d of [53, 100, 120, 125]) assert.equal(rowsOf(d, 0, 22).rows, 3);
  assert.equal(rowsOf(-120, 0, 22).rows, -3);
  assert.equal(rowsOf(240, 0, 22).rows, 6);
  assert.equal(rowsOf(3, 1, 22).rows, 3); // Firefox, in lines
});

test('small steps of a touchpad add up to rows, and turn at once', () => {
  let rest = 0, rows = 0;
  for (let i = 0; i < 11; i++) { const r = rowsOf(8, 0, 22, rest); rest = r.rest; rows += r.rows; }
  assert.equal(rows, 4);
  assert.deepEqual(rowsOf(-4, 0, 22, 20), { rows: 0, rest: -4 });
});

test('the list always stops at the edge of a row', () => {
  assert.equal(nextTop(0, 3, 22), 66);
  assert.equal(nextTop(1326, -3, 22), 58 * 22); // from the end, which is between rows
  assert.equal(nextTop(70, 3, 22), 132);
  assert.equal(nextTop(22, -3, 22), 0);
});
