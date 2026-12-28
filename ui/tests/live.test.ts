import assert from 'node:assert/strict';
import { type TestContext, test } from 'node:test';
import { eventsIn, pauseAfter } from '../src/live/events.ts';
import { Pacer } from '../src/live/pacer.ts';
import { keysOf } from '../src/workItem/keys.ts';

test('the stream is split into its events, whatever pieces it comes in', () => {
  const stream =
    ':\n\nevent: running_turns\ndata: {"turns":[]}\n\nevent: work_item_changed\ndata: {"work_item":"W-3"}\n\nevent: wo';
  const want = [
    { name: 'running_turns', data: '{"turns":[]}' },
    { name: 'work_item_changed', data: '{"work_item":"W-3"}' },
  ];
  assert.deepEqual(eventsIn(stream), { events: want, rest: 'event: wo' });
  let text = '';
  const got = [];
  for (const piece of stream) {
    const { events, rest } = eventsIn(text + piece);
    got.push(...events);
    text = rest;
  }
  assert.deepEqual(got, want);
});

test('the pauses between the tries grow to a minute, and differ between pages', () => {
  assert.deepEqual(
    [1, 2, 3, 6, 7, 2000].map((failures) => pauseAfter(failures, 1)),
    [1000, 2000, 4000, 32_000, 60_000, 60_000],
  );
  assert.equal(pauseAfter(3, 0), 2000);
});

/** A pacer over a clock that the test moves, and at which times it read. */
function paced(t: TestContext) {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'] });
  const reads: number[] = [];
  let can = true;
  const pacer = new Pacer(() => {
    if (can) {
      reads.push(Date.now());
      pacer.started();
    }
  }, 2000);
  return {
    pacer,
    reads,
    after: (time: number) => t.mock.timers.tick(time),
    allow: (allowed: boolean) => {
      can = allowed;
    },
  };
}

test('several changes are one read, and the next one waits for its answer and the pause', (t) => {
  const { pacer, reads, after } = paced(t);
  pacer.changed();
  after(200);
  pacer.changed();
  after(100);
  assert.deepEqual(reads, [300]);
  // The answer may lack what changes meanwhile, however long it takes.
  pacer.changed();
  after(5000);
  assert.deepEqual(reads, [300]);
  pacer.settled();
  after(1999);
  pacer.changed();
  assert.deepEqual(reads, [300]);
  after(1);
  assert.deepEqual(reads, [300, 7300]);
  pacer.settled();
  after(60_000);
  assert.deepEqual(reads, [300, 7300]);
});

test('a failed read is repeated without a change, after pauses that grow until one succeeds', (t) => {
  t.mock.method(Math, 'random', () => 1);
  const { pacer, reads, after } = paced(t);
  pacer.changed();
  after(300);
  pacer.failed();
  // A change does not bring the next try forward.
  pacer.changed();
  after(2000);
  pacer.failed();
  after(2000);
  pacer.failed();
  after(3999);
  assert.deepEqual(reads, [300, 2300, 4300]);
  after(1);
  assert.deepEqual(reads, [300, 2300, 4300, 8300]);
  pacer.settled();
  after(60_000);
  assert.equal(reads.length, 4);
  pacer.changed();
  after(300);
  assert.equal(reads.length, 5);
});

test('what may have been missed is read without a pause, and once', (t) => {
  const { pacer, reads, after, allow } = paced(t);
  pacer.started();
  pacer.missed();
  after(500);
  assert.deepEqual(reads, []);
  pacer.changed();
  pacer.settled();
  after(0);
  assert.deepEqual(reads, [500]);
  pacer.settled();
  // While nobody sees the tab, nothing is read, and nothing forgotten.
  allow(false);
  pacer.changed();
  after(60_000);
  assert.deepEqual(reads, [500]);
  allow(true);
  pacer.missed();
  after(0);
  assert.deepEqual(reads, [500, 60_500]);
});

test('a read that somebody asked for has the changes until then', (t) => {
  const { pacer, reads, after } = paced(t);
  pacer.changed();
  pacer.started();
  pacer.settled();
  after(60_000);
  assert.deepEqual(reads, []);
});

test('an entry keeps its key when others come before it', () => {
  const message = { kind: 'message', at: '2026-12-20T09:00:00Z' } as const;
  const later = { ...message, at: '2026-12-20T10:00:00Z' };
  const round = { kind: 'question_round', at: later.at, reference: 'R1' } as const;
  const before = keysOf([message, message, round]);
  assert.equal(new Set(before).size, 3);
  const after = keysOf([message, message, later, round]);
  assert.deepEqual([after[0], after[1], after[3]], before);
});
