import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { WorkItem } from '../src/api/client.ts';
import { choices, type Filters, narrow, readFilters, sorted, writeFilters } from '../src/home/filters.ts';

test('the page opens with everything that needs a person or runs', () => {
  assert.deepEqual(readFilters(''), { repository: '', workflow: '', mine: false, state: '', order: 'newest' });
  assert.equal(writeFilters(readFilters('')), '');
});

test('the address keeps the filters', () => {
  const filters: Filters = {
    repository: 'acme/widgets & co',
    workflow: 'delivery',
    mine: true,
    state: 'not_started',
    order: 'title',
  };
  assert.deepEqual(readFilters(writeFilters(filters)), filters);
  assert.equal(writeFilters({ ...readFilters(''), state: 'closed' }), '?state=closed');
});

test('a state or an order that there is not is no filter', () => {
  // The Work Items of the last two are under "Running" or "Needs you".
  for (const value of ['unknown', 'toString', '', 'running', 'human_handoff']) {
    assert.deepEqual(readFilters(`?state=${value}&order=${value}`), readFilters(''));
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

test('the order goes by the number of the reference, or by the title', () => {
  const items = ['W-9 Sort', 'W-10 Name', 'W-2 Check'].map((text): WorkItem => {
    const [reference = '', title = ''] = text.split(' ');
    return { reference, title, repository: 'acme/widgets', state: 'closed' };
  });
  const references = (order: Filters['order']) => sorted(items, order).map(({ reference }) => reference);
  assert.deepEqual(references('newest'), ['W-10', 'W-9', 'W-2']);
  assert.deepEqual(references('oldest'), ['W-2', 'W-9', 'W-10']);
  assert.deepEqual(references('title'), ['W-2', 'W-10', 'W-9']);
});
