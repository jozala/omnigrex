import assert from 'node:assert/strict';
import { test } from 'node:test';
import { amount, count, sum } from '../src/usage/amounts.ts';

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

test('costs add up exactly, so that a sum is never a cent off', () => {
  assert.equal(amount(String(15.163 + 14.972)), '$30.13', 'what a sum of floating-point numbers would show');
  for (const [costs, want] of [
    [['15.163', '14.972'], '30.135'],
    [['4.200426999999999997', '0.0004', '10.1'], '14.300826999999999997'],
    [['0.004', '0.004', '0.004'], '0.012'],
    [['1234.5', '1000'], '2234.5'],
    [['2', '3'], '5.0'],
    [['0.05'], '0.05'],
  ] as const) {
    assert.equal(sum([...costs]), want);
  }
  assert.equal(amount(sum(['15.163', '14.972'])), '$30.14');
});
