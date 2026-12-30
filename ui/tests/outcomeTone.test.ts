import assert from 'node:assert/strict';
import { test } from 'node:test';
import { outcomeTone } from '../src/components/outcomeTone.ts';
import { type Run, resultOf } from '../src/workItem/runs.ts';

const run = (outcome: string, outcome_kind?: string): Run => ({
  id: 'run',
  stage: 'develop',
  ended: '2026-12-28T09:00:00Z',
  said: [{ kind: 'outcome', at: '2026-12-28T09:00:00Z', outcome, outcome_kind }],
});

test('the same declaration provides its custom name and kind-based appearance', () => {
  for (const kind of ['change_proposal_published', 'plan_published', 'review_approved']) {
    for (const name of ['custom_result', 'ready']) {
      const result = resultOf(run(name, kind));
      assert.equal(result?.outcome, name);
      assert.equal(outcomeTone(result?.outcome_kind), 'success');
    }
  }
  for (const kind of ['blocked', 'review_changes_requested']) {
    assert.equal(outcomeTone(resultOf(run('custom', kind))?.outcome_kind), 'attention');
  }
  for (const kind of [undefined, 'unknown', 'done']) {
    for (const name of ['published', 'approved', 'passed', 'merged']) {
      assert.equal(outcomeTone(resultOf(run(name, kind))?.outcome_kind), 'neutral');
    }
  }
  assert.equal(outcomeTone(resultOf(run('ask', 'needs_human_input'))?.outcome_kind), 'neutral');
  assert.equal(outcomeTone(), 'neutral');
});
