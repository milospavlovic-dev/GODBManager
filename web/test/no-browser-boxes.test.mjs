import test from 'node:test';
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { t } from '../js/i18n/en.js';

// Questions and messages are windows of ours (ui/sure.js), not the browser's.
test('no confirm, alert or prompt of the browser', () => {
  const dir = new URL('../js/', import.meta.url);
  const found = [], words = new Set();
  for (const f of readdirSync(dir, { recursive: true }).filter((n) => n.endsWith('.js') && !n.includes('vendor'))) {
    const text = readFileSync(new URL(f, dir), 'utf8');
    if (/(^|[^.\w])(window\.)?(confirm|alert|prompt)\(/m.test(text)) found.push(f);
    for (const m of text.matchAll(/\bsure\('(\w+)'/g)) words.add(m[1]);
  }
  assert.deepEqual(found, []);
  assert.deepEqual([...words].filter((w) => !t.sure[w]), []);
});
