import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { TimelineEntry } from '../src/api/client.ts';
import { attemptsOf, currentOf, outcomeOf, repeats, runsOf } from '../src/workItem/runs.ts';

const at = (minute: number) => new Date(Date.UTC(2026, 11, 20, 9, minute)).toISOString();
const entry = (kind: TimelineEntry['kind'], minute: number, more: Partial<TimelineEntry> = {}): TimelineEntry => ({
  kind,
  at: at(minute),
  ...more,
});
const stage = 'develop';

/** What stands in each Attempt: the Stage of a run with its outcome, or the kind of an entry. */
const told = (entries: TimelineEntry[]) =>
  attemptsOf(entries).map(({ items }) =>
    items.map((item) => ('run' in item ? `${item.run.stage} ${outcomeOf(item.run)}` : item.entry.kind)),
  );

test('a run stands where it started, with all that it declared', () => {
  const entries = [
    entry('attempt_started', 0, { attempt: 1 }),
    entry('stage_started', 0, { stage }),
    entry('outcome', 1, { stage, outcome: 'needs_input' }),
    entry('question_round', 2, { reference: 'R1' }),
    entry('outcome', 3, { stage, outcome: 'published' }),
    entry('stage_ended', 3, { stage }),
    entry('stage_started', 4, { stage }),
  ];
  assert.deepEqual(told(entries), [['develop published', 'question_round', 'develop undefined']]);
  const runs = runsOf(attemptsOf(entries));
  assert.deepEqual(
    runs.map(({ said }) => said.length),
    [2, 0],
  );
  assert.equal(currentOf(runs, { state: 'running' }), runs[1]);
  assert.equal(currentOf(runs, { state: 'human_handoff' }), undefined);
});

test('an outcome without a start is a run of its own', () => {
  const outcome = (minute: number, name: string) => entry('outcome', minute, { stage, outcome: name });
  assert.deepEqual(told([outcome(0, 'failed'), outcome(1, 'published')]), [['develop failed', 'develop published']]);
});

test('what a person did to start an Attempt stands in it', () => {
  const entries = [
    entry('message', 0),
    entry('human_action', 1),
    entry('message', 1),
    entry('attempt_started', 1, { attempt: 1 }),
  ];
  assert.deepEqual(told(entries), [['message'], ['human_action', 'message']]);
});

test('the ID of an entry stays when others come before and after it', () => {
  const run = entry('stage_started', 5, { stage });
  const ids = (entries: TimelineEntry[]) => runsOf(attemptsOf(entries)).map(({ id }) => id);
  assert.deepEqual(ids([entry('message', 1), run, entry('message', 6)]), ids([run]));
});

test('a Human Handoff repeats the report whole or cut, and nothing else', () => {
  const report = 'The licence is open. '.repeat(200).trim();
  const text = `Stage develop declared blocked: ${report}`;
  assert.ok(repeats(text, report));
  assert.ok(repeats(`${text.slice(0, 3997)}...`, report));
  assert.ok(!repeats('The checks could not be read...', report));
  assert.ok(!repeats(`${text} Publishing it failed.`, report));
  assert.ok(!repeats(text, undefined));
});
