import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { TimelineEntry } from '../src/api/client.ts';
import { attemptsOf, currentOf, latestOf, outcomeOf, repeats, runsOf } from '../src/workItem/runs.ts';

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

const person = { kind: 'user', name: 'Ann' } as const;

test('what a person did to start an Attempt stands in it', () => {
  const entries = [
    entry('message', 0, { author: person }),
    entry('human_action', 1, { author: person }),
    entry('message', 1, { author: person }),
    entry('attempt_started', 1, { attempt: 1 }),
  ];
  assert.deepEqual(told(entries), [['message'], ['human_action', 'message']]);
});

test('the cause of an Attempt stands in it, also when the end of the one before comes after it', () => {
  const agent = { kind: 'agent', name: 'reviewer' } as const;
  const entries = [
    entry('attempt_started', 0, { attempt: 1 }),
    entry('stage_started', 0, { stage }),
    entry('review', 4, { author: person }),
    // Omnigrex tells what no Stage said before the ends of the same time.
    entry('review', 5, { author: { kind: 'code_host_user', name: 'bob' } }),
    entry('message', 5, { author: agent }),
    entry('outcome', 5, { stage, outcome: 'approved' }),
    entry('stage_ended', 5, { stage }),
    entry('attempt_completed', 5, { attempt: 1 }),
    entry('attempt_started', 5, { attempt: 2 }),
  ];
  assert.deepEqual(told(entries), [['develop approved', 'review', 'message', 'attempt_completed'], ['review']]);
});

test('an outcome that only asked is not the result of a run that ended', () => {
  const asked = [
    entry('stage_started', 0, { stage }),
    entry('question_round', 1, { reference: 'R1' }),
    entry('outcome', 2, { stage, outcome: 'needs_input' }),
  ];
  const answer = entry('answer', 3, { reference: 'A1', target: 'R1' });
  const end = entry('stage_ended', 4, { stage });
  const result = (...entries: TimelineEntry[]) => runsOf(attemptsOf(entries)).map(outcomeOf);
  assert.deepEqual(result(...asked, answer, end), [undefined]);
  assert.deepEqual(result(...asked, end, entry('attempt_cancelled', 4)), [undefined]);
  assert.deepEqual(result(...asked, answer, entry('outcome', 4, { stage, outcome: 'published' }), end), ['published']);
  // A question of an earlier run says nothing about a later one.
  const later = [
    ...asked,
    end,
    entry('stage_started', 5, { stage: 'review' }),
    entry('outcome', 6, { stage: 'review', outcome: 'approved' }),
  ];
  const over = [entry('stage_ended', 6, { stage: 'review' }), entry('attempt_cancelled', 6)];
  assert.deepEqual(result(...later, ...over), ['needs_input', 'approved']);
  // So does a Human Handoff that ends the wait, but not one that tells what the agent declared, or that comes later.
  const handoff = (minute: number, text: string) => entry('human_handoff', minute, { attempt: 1, text });
  const failed = 'The comment could not be written.';
  assert.deepEqual(result(...asked, end, handoff(4, failed)), [undefined]);
  assert.deepEqual(result(...asked, end, handoff(5, failed)), ['needs_input']);
  const blocked = [...asked, entry('outcome', 4, { stage, outcome: 'blocked', text: 'No access.' }), end];
  assert.deepEqual(result(...blocked, handoff(4, 'Stage develop declared blocked: No access.')), ['blocked']);
  // An agent may also finish without waiting for the answer.
  assert.deepEqual(result(...asked, end, entry('attempt_completed', 4)), ['needs_input']);
});

test('the latest item is the one of the last entry', () => {
  const entries = [
    entry('stage_started', 0, { stage }),
    entry('question_round', 1, { reference: 'R1' }),
    entry('stage_ended', 2, { stage }),
  ];
  const latest = (told: TimelineEntry[]) => latestOf(told, attemptsOf(told));
  assert.equal(latest(entries), `stage_started-${at(0)}`);
  assert.equal(latest(entries.slice(0, 2)), 'R1');
  assert.equal(latest([]), undefined);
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
