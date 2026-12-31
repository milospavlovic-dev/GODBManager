import test from 'node:test';
import assert from 'node:assert/strict';
import { fit } from '../js/ui/splitter.js';

test('both sides of a splitter stay in view', () => {
  assert.deepEqual([-50, 10, 200.4, 480, 900].map((x) => fit(x, 500)), [60, 60, 200, 440, 440]);
  assert.equal(fit(200, 0), 60); // not laid out yet
});
