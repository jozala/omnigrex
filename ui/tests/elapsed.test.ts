import assert from 'node:assert/strict';
import { test } from 'node:test';
import { elapsed } from '../src/overview/elapsed.ts';

test('the elapsed time has its two largest units', () => {
  const minutes = 60_000;
  for (const [time, want] of [
    [-5 * minutes, 'less than 1 min'],
    [59_999, 'less than 1 min'],
    [minutes, '1 min'],
    [59 * minutes, '59 min'],
    [60 * minutes, '1 h'],
    [125 * minutes, '2 h 5 min'],
    [24 * 60 * minutes, '1 d'],
    [(3 * 24 * 60 + 4 * 60 + 59) * minutes, '3 d 4 h'],
  ] as const) {
    assert.equal(elapsed(1_000_000, 1_000_000 + time), want);
  }
});
