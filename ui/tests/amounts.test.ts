import assert from 'node:assert/strict';
import { test } from 'node:test';
import { amount, count } from '../src/usage/amounts.ts';

test('a cost has two decimals, and one below a cent does not look free', () => {
  for (const [cost, want] of [
    ['4.200426999999999997', '$4.20'],
    ['0.005', '< $0.01'],
    ['0.0099', '< $0.01'],
    ['0.00000010000000000000001', '< $0.01'],
    ['0.00999999999999999999', '< $0.01'],
    ['0.01', '$0.01'],
    ['1.0049999999999999', '$1.00'],
    ['1.005', '$1.01'],
    ['0.996', '$1.00'],
    ['1234.5', '$1,234.50'],
  ] as const) {
    assert.equal(amount(cost), want);
  }
});

test('a count is shown in full', () => {
  assert.equal(count(1_234_567), '1,234,567');
});
