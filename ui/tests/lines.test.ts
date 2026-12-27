import assert from 'node:assert/strict';
import { test } from 'node:test';
import { linesOf } from '../src/workItem/lines.ts';

test('an inline comment tells its lines and the side of the change', () => {
  const comment = { path: 'a.md', text: '' };
  for (const [lines, want] of [
    [{ side: 'after' }, 'the whole file'],
    [{ side: 'after', start_line: 12, line: 12 }, 'line 12'],
    [{ side: 'before', start_line: 12, line: 17 }, 'lines 12-17 before the change'],
    [
      { side: 'after', start_side: 'before', start_line: 12, line: 17 },
      'line 12 before the change to line 17 after it',
    ],
    [
      { side: 'after', start_side: 'before', start_line: 12, line: 12 },
      'line 12 before the change to line 12 after it',
    ],
  ] as const) {
    assert.equal(linesOf({ ...comment, ...lines }), want);
  }
});
