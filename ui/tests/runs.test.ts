import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { TimelineEntry } from '../src/api/client.ts';
import {
  attemptsOf,
  currentOf,
  latestOf,
  outcomeOf,
  repeats,
  reportOf,
  resultOf,
  roundOf,
  runsOf,
} from '../src/workItem/runs.ts';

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
    entry('outcome', 1, { stage, outcome: 'needs_input', outcome_kind: 'needs_human_input' }),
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
  assert.equal(currentOf(runs, { state: 'waiting_for_input' }), runs[1]);
  assert.equal(currentOf(runs, { state: 'waiting_for_input', merged: true }), undefined);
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

const results = (entries: TimelineEntry[]) => runsOf(attemptsOf(entries)).map(outcomeOf);

test('an ended input yield has no result regardless of answers, questions, or handoff text', () => {
  const start = entry('stage_started', 0, { stage });
  const question = entry('question_round', 1, { reference: 'R1' });
  const answer = entry('answer', 2, { reference: 'A1', target: 'R1' });
  const yieldInput = entry('outcome', 3, {
    stage,
    outcome: 'please_decide',
    outcome_kind: 'needs_human_input',
    text: 'Which option?',
  });
  const end = entry('stage_ended', 4, { stage });
  for (const before of [[], [question], [question, answer], [answer]]) {
    for (const after of [
      [],
      [answer],
      [entry('attempt_cancelled', 4)],
      [entry('human_handoff', 4, { text: 'An unrelated failure.' })],
      [entry('human_handoff', 5, { text: 'Stage develop declared please_decide: Which option?' })],
    ]) {
      assert.deepEqual(results([start, ...before, yieldInput, end, ...after]), [undefined]);
    }
  }
  // The declaration and its report stay in the expanded history.
  const run = runsOf(attemptsOf([start, yieldInput, end]))[0];
  assert.deepEqual(run?.said, [yieldInput]);
  assert.deepEqual(results([start, question, yieldInput]), ['please_decide']);
});

test('a real result survives an open question and a same-time handoff that does not repeat its report', () => {
  const entries = [
    entry('stage_started', 0, { stage }),
    entry('question_round', 1, { reference: 'R1', open: true }),
    entry('outcome', 2, { stage, outcome: 'cannot_continue', outcome_kind: 'blocked', text: 'No access.' }),
    entry('stage_ended', 2, { stage }),
    entry('human_handoff', 2, { text: 'The comment could not be written.' }),
  ];
  assert.deepEqual(results(entries), ['cannot_continue']);
});

test('the last declaration wins, never a later Stage output or an older substantive outcome', () => {
  const start = entry('stage_started', 0, { stage });
  const yieldInput = entry('outcome', 1, { stage, outcome: 'ask', outcome_kind: 'needs_human_input' });
  const published = entry('outcome', 2, {
    stage,
    outcome: 'ready',
    outcome_kind: 'change_proposal_published',
    text: 'Ready.',
  });
  const output = entry('stage_output', 3, { stage, outcome: 'ask', text: 'Long report.' });
  const end = entry('stage_ended', 4, { stage });
  assert.deepEqual(results([start, yieldInput, published, output, end]), ['ready']);
  const run = runsOf(attemptsOf([start, yieldInput, published, output, end]))[0];
  assert.ok(run);
  assert.equal(resultOf(run)?.outcome_kind, 'change_proposal_published');
  assert.equal(reportOf(run.said), 'Ready.');
  assert.deepEqual(results([start, published, yieldInput, end]), [undefined]);
  assert.deepEqual(results([start, output, end]), [undefined]);
});

test('unknown historical kinds keep their names without inferring meaning', () => {
  for (const outcome of ['needs_input', 'published', 'custom']) {
    for (const outcome_kind of [undefined, 'future_kind']) {
      assert.deepEqual(
        results([
          entry('stage_started', 0, { stage }),
          entry('question_round', 1),
          entry('outcome', 2, { stage, outcome, outcome_kind }),
          entry('stage_ended', 3, { stage }),
          entry('human_handoff', 3, { text: 'Something else.' }),
        ]),
        [outcome],
      );
    }
  }
});

test('hidden yields do not merge later activations, including missing starts and new Attempts', () => {
  const entries = [
    entry('attempt_started', 0, { attempt: 1 }),
    entry('stage_started', 0, { stage }),
    entry('outcome', 1, { stage, outcome: 'ask', outcome_kind: 'needs_human_input' }),
    entry('stage_ended', 2, { stage }),
    entry('outcome', 3, { stage, outcome: 'ready', outcome_kind: 'done' }),
    entry('stage_output', 3, { stage, outcome: 'other' }),
    entry('stage_ended', 3, { stage }),
    entry('attempt_started', 4, { attempt: 2 }),
    entry('stage_started', 4, { stage }),
    entry('outcome', 5, { stage, outcome: 'again', outcome_kind: 'done' }),
    entry('stage_ended', 5, { stage }),
  ];
  assert.deepEqual(told(entries), [['develop undefined', 'develop ready'], ['develop again']]);
  assert.deepEqual(
    runsOf(attemptsOf(entries)).map(({ said }) => said.length),
    [1, 2, 1],
  );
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

test('current waiting presentation keeps open and answered rounds, independently of declarations', () => {
  const question = entry('question_round', 1, { reference: 'R1', open: true });
  const answer = entry('answer', 2, { target: 'R1' });
  assert.deepEqual(roundOf([question]), { open: question, answered: false });
  assert.deepEqual(roundOf([{ ...question, open: false }, answer]), { open: undefined, answered: true });
  assert.deepEqual(roundOf([]), { open: undefined, answered: false });
});

test('handoff deduplication hides only repeated text and cannot change the declared result', () => {
  for (const text of ['Stage develop declared stop: No access.', 'A different failure.']) {
    const entries = [
      entry('stage_started', 0, { stage }),
      entry('outcome', 1, { stage, outcome: 'stop', outcome_kind: 'blocked', text: 'No access.' }),
      entry('stage_ended', 1, { stage }),
      entry('human_handoff', 1, { text }),
    ];
    assert.deepEqual(results(entries), ['stop']);
    const handoff = attemptsOf(entries)[0]?.items.at(-1);
    assert.ok(handoff && 'entry' in handoff);
    assert.equal(handoff.entry.text, text.startsWith('Stage ') ? undefined : text);
  }
});
