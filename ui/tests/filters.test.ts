import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { WorkItem } from '../src/api/client.ts';
import { choices, type Filters, narrow, readFilters, writeFilters } from '../src/overview/filters.ts';

test('the page opens with the active Work Items of everything', () => {
  assert.deepEqual(readFilters(''), { state: 'active', repository: '', workflow: '' });
  assert.equal(writeFilters(readFilters('')), '');
});

test('the address keeps the filters', () => {
  const filters: Filters = { state: 'not_started', repository: 'acme/widgets & co', workflow: 'delivery' };
  assert.deepEqual(readFilters(writeFilters(filters)), filters);
});

test('a state that there is not is no filter', () => {
  for (const state of ['unknown', 'toString', '']) {
    assert.equal(readFilters(`?state=${state}`).state, 'active');
  }
});

const workItems: WorkItem[] = [
  { reference: 'W-3', title: 'Three', repository: 'acme/widgets', workflow: 'delivery', state: 'idle' },
  { reference: 'W-2', title: 'Two', repository: 'acme/gadgets', workflow: 'delivery', state: 'idle' },
  { reference: 'W-1', title: 'One', repository: 'acme/widgets', state: 'not_started' },
];

test('the filters narrow the list together', () => {
  const references = (filters: Partial<Filters>) =>
    narrow(workItems, { ...readFilters(''), ...filters }).map((item) => item.reference);
  assert.deepEqual(references({}), ['W-3', 'W-2', 'W-1']);
  assert.deepEqual(references({ repository: 'acme/widgets' }), ['W-3', 'W-1']);
  assert.deepEqual(references({ workflow: 'delivery' }), ['W-3', 'W-2']);
  assert.deepEqual(references({ repository: 'acme/widgets', workflow: 'delivery' }), ['W-3']);
});

test('a filter offers what the listed Work Items have, and keeps the selected value', () => {
  assert.deepEqual(choices(['b', 'a', 'b', undefined], ''), ['a', 'b']);
  assert.deepEqual(choices(['b'], 'gone'), ['b', 'gone']);
});
