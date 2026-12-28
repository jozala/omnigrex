import type { Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { phone } from './appShell';
import { test } from './events';
import {
  ann,
  attempt,
  desktop,
  expectFits,
  expectOnlyLines,
  expectWhole,
  linesSeen,
  long,
  minute,
  omnigrex,
  pageOf,
  placesOf,
  rowsOf,
  run,
  sizes,
  timelineOf,
  toggleIn,
  words,
  writer,
} from './reading';

// Slice D4 of the redesign, the timeline of a Work Item (RD-4, RD-5; redesign plan section 3.3). Like every other entry,
// one run of a Stage is an article in the region "Timeline". A long text has more lines than fit (reading.ts).

const bob: Schemas['Author'] = { kind: 'code_host_user', name: 'bob' };
const remark = (at: number, text: string): Schemas['TimelineEntry'] => ({
  kind: 'message',
  at: minute(at),
  author: bob,
  text,
});
const handoff = (number: number, at: number, cause: string, text?: string): Schemas['TimelineEntry'] => ({
  kind: 'human_handoff',
  at: minute(at),
  author: omnigrex,
  attempt: number,
  cause,
  text,
});
const blocked = 'The agent is blocked and needs a person.';

const show = (page: Page, timeline: Schemas['TimelineEntry'][], workItem: Partial<Schemas['WorkItem']> = {}) =>
  answer(page, { pages: [pageOf(workItem, timeline)] });

/** Two Attempts, the second of which has ended. */
const delivered = [
  remark(-5, 'Before the work.'),
  attempt(1, 0),
  ...run('drafting', { from: 0, to: 34, outcome: 'blocked', text: long('first') }),
  handoff(1, 34, blocked, `Stage drafting declared blocked: ${long('first')}`),
  attempt(2, 50),
  ...run('drafting', { from: 50, to: 73, outcome: 'published', text: long('second') }),
  ...run('ci', { from: 73, to: 149, outcome: 'passed' }),
  remark(150, 'After the checks.'),
  ...run('proofreading', { from: 151, to: 156, outcome: 'approved', text: long('third') }),
  { kind: 'attempt_completed', at: minute(156), attempt: 2 },
] satisfies Schemas['TimelineEntry'][];

for (const [size, viewport] of sizes) {
  test.describe(`on a ${size}`, () => {
    test.use({ viewport });

    test('each run of a Stage is one row, by Attempt, the oldest first', async ({ page }) => {
      await show(page, delivered, { state: 'completed' });
      await page.goto('/work-items/W-3');
      const timeline = timelineOf(page);
      const [drafting, ci, proofreading] = ['drafting', 'ci', 'proofreading'].map((stage) => rowsOf(page, stage));
      if (!drafting || !ci || !proofreading) {
        throw new Error('there are three Stages');
      }
      // The start, the end, and the outcome have no entries of their own.
      await expect(drafting).toHaveCount(2);
      await expect(ci).toHaveCount(1);
      await expect(proofreading).toHaveCount(1);
      for (const [row, outcome, duration] of [
        [drafting.nth(0), 'blocked', '34 min'],
        [drafting.nth(1), 'published', '23 min'],
        [ci, 'passed', '1 h 16 min'],
        [proofreading, 'approved', '5 min'],
      ] as const) {
        const seen = async () => (await linesSeen(row)).join(' ');
        await expect.poll(seen).toContain(outcome);
        await expect.poll(seen).toContain(duration);
      }

      const heading = (number: number) =>
        timeline.getByRole('heading', { name: new RegExp(`^Attempt ${number}(?!\\d)`) });
      const order = [
        timeline.getByText('Before the work.'),
        drafting.nth(0),
        timeline.getByText(blocked),
        heading(2),
        drafting.nth(1),
        ci,
        timeline.getByText('After the checks.'),
        proofreading,
      ];
      const tops: number[] = [];
      for (const part of order) {
        await expect(part).toHaveCount(1);
        tops.push((await placesOf(part))[0]?.top ?? Number.NaN);
      }
      expect(tops, 'the places of the entries from top to bottom').toEqual([...tops].sort((one, other) => one - other));
      const [[first], [second]] = [await placesOf(heading(1)), await placesOf(drafting.nth(0))];
      expect(first?.top, 'the heading of Attempt 1 above its first run').toBeLessThan(second?.top ?? 0);
      // How an Attempt ended is still told.
      await expect(timeline.getByText(/completed/i)).not.toHaveCount(0);
      await expectFits(page);
    });

    test('report-opens-on-click, and what people wrote is never shortened', async ({ page }) => {
      const by = { at: minute(40), author: ann };
      const outputs: Schemas['TimelineEntry'] = {
        kind: 'stage_output',
        at: minute(73),
        author: writer,
        stage: 'drafting',
        outcome: 'published',
        text: 'The notes of the writer.',
      };
      // The report is Markdown, whose signs nobody has to read, and has a word that no phone is wide enough for.
      const report = `**second1** ${long('second').slice('second1 '.length)}\n\n[The guide](https://docs.example/) and \`${'a_long_name_'.repeat(12)}\``;
      const [started, ...ended] = run('drafting', { from: 50, to: 73, outcome: 'published', text: report });
      if (!started) {
        throw new Error('a run has a start');
      }
      await show(page, [
        attempt(1, 0),
        ...run('drafting', { from: 0, to: 34, outcome: 'blocked', text: long('first') }),
        { ...by, kind: 'message', text: long('message') },
        { ...by, kind: 'human_action', text: long('action') },
        { ...by, kind: 'steering', reference: 'A1', text: long('steering') },
        { ...by, kind: 'amendment', reference: 'A2', target: 'A1', text: long('amendment') },
        { ...by, kind: 'review', text: long('review'), review: { verdict: 'commented' } },
        remark(41, long('comment')),
        started,
        {
          kind: 'question_round',
          at: minute(52),
          author: writer,
          reference: 'R1',
          questions: [{ id: 'q', text: 'Which tone?' }],
        },
        {
          ...by,
          at: minute(60),
          kind: 'answer',
          reference: 'A3',
          target: 'R1',
          answers: [{ question: 'q', text: long('answer') }],
        },
        ...ended.toSpliced(1, 0, outputs),
        ...run('ci', { from: 73 }),
      ]);
      await page.goto('/work-items/W-3');
      const timeline = timelineOf(page);
      for (const name of ['message', 'action', 'steering', 'amendment', 'review', 'comment', 'answer']) {
        await expectWhole(timeline, name);
      }

      const row = rowsOf(page, 'drafting').filter({ hasText: 'published' }).filter({ hasText: 'second1' });
      await expectOnlyLines(row, 'second', 2);
      expect((await linesSeen(row)).join(' ')).not.toContain('**');
      await toggleIn(row).click();
      await expectWhole(row, 'second');
      await expect(row.getByRole('link', { name: 'The guide' })).toBeVisible();
      await expect(timeline.getByText('The notes of the writer.')).toBeVisible();
      await expectFits(page);
      // Only the one that the person clicked opens.
      await expectOnlyLines(rowsOf(page, 'drafting').first(), 'first', 2);
      await toggleIn(row).click();
      await expectOnlyLines(row, 'second', 2);
    });

    test('report-opens-on-click by keyboard, and says whether it is open', async ({ page }) => {
      await show(page, delivered, { state: 'completed' });
      await page.goto('/work-items/W-3');
      const row = rowsOf(page, 'proofreading').filter({ hasText: 'approved' });
      await expectOnlyLines(row, 'third', 2);
      const toggle = toggleIn(row);
      const open = () =>
        toggle.evaluate(
          (control) => control.getAttribute('aria-expanded') ?? String(control.closest('details')?.open ?? 'unknown'),
        );
      expect(await open()).toBe('false');
      // Tab leads from the row before to this one.
      await toggleIn(rowsOf(page, 'drafting').last()).focus();
      const focused = () => toggle.evaluate((control) => control === document.activeElement);
      for (let presses = 0; presses < 10 && !(await focused()); presses++) {
        await page.keyboard.press('Tab');
      }
      await expect(toggle).toBeFocused();
      await page.keyboard.press('Enter');
      await expectWhole(row, 'third');
      expect(await open()).toBe('true');
      await expect(toggle).toBeFocused();
      await page.keyboard.press('Space');
      await expectOnlyLines(row, 'third', 2);
      expect(await open()).toBe('false');
    });
  });
}

test('a run that asked a person and then went on is one row, with its last outcome', async ({ page, events }) => {
  const [started, published, ended] = run('drafting', { from: 0, to: 34, outcome: 'published', text: 'Wrote it.' });
  const [, waiting] = run('drafting', { from: 0, to: 5, outcome: 'waiting', text: 'Asked for the tone.' });
  if (!started || !published || !ended || !waiting) {
    throw new Error('a run has a start, an outcome, and an end');
  }
  const asks: Schemas['TimelineEntry'] = {
    kind: 'question_round',
    at: minute(5),
    author: writer,
    reference: 'R1',
    questions: [{ id: 'q', text: 'Which tone?' }],
  };
  const given: Schemas['TimelineEntry'] = {
    kind: 'answer',
    at: minute(20),
    author: ann,
    reference: 'A1',
    target: 'R1',
    answers: [{ question: 'q', text: 'A warm one.' }],
  };
  await show(page, [attempt(1, 0), started, { ...asks, open: true }, waiting], {
    state: 'waiting_for_input',
    active_stage: 'drafting',
  });
  await page.goto('/work-items/W-3');
  await expect(rowsOf(page, 'drafting')).toHaveCount(1);
  await expect.poll(events.open).toBe(1);

  await show(page, [attempt(1, 0), started, asks, waiting, given, published, ended], { state: 'idle' });
  await events.changed('W-3');
  await expect(timelineOf(page).getByText('A warm one.')).toBeVisible();
  await expect(rowsOf(page, 'drafting')).toHaveCount(1);
  await expect(rowsOf(page, 'drafting')).toContainText('published');
  await expect(rowsOf(page, 'drafting')).toContainText('34 min');
});

const jump = (page: Page) => page.getByRole('link', { name: 'Jump to latest' });

test('"Jump to latest" leads to the latest entry', async ({ page }) => {
  const talk = Array.from({ length: 30 }, (_, index) => remark(40 + index, `Remark ${index + 1}.\n\nAnd more.`));
  const drafted = run('drafting', { from: 0, to: 34, outcome: 'published', text: long('first') });
  await show(page, [attempt(1, 0), ...drafted, ...talk, remark(90, 'The last word.')], { state: 'idle' });
  for (const [, viewport] of sizes) {
    await page.setViewportSize(viewport);
    await page.goto('/work-items/W-3');
    const last = timelineOf(page).getByText('The last word.');
    await expect(last).toBeAttached();
    await expect(last).not.toBeInViewport();
    await expect(jump(page)).toBeVisible();
    await jump(page).click();
    await expect(last).toBeInViewport();
  }
});

/** The part of the address that names the latest run of stage: the ID of its row, of what holds that row alone, or in it. */
async function addressOf(page: Page, stage: string): Promise<string> {
  const id = await rowsOf(page, stage)
    .last()
    .evaluate((row) => {
      const around = row.closest('[id]');
      const alone = around?.querySelectorAll('article').length ?? 0;
      return (around === row || alone === 1 ? around : row.querySelector('[id]'))?.id;
    });
  expect(id, `the ID of the row of ${stage}`).toBeTruthy();
  return `#${id}`;
}

for (const [size, viewport] of sizes) {
  test(`address-opens-its-entry, on a ${size}`, async ({ page }) => {
    await page.setViewportSize(viewport);
    // The latest entry is the run that ended last.
    const timeline = delivered.slice(0, -1);
    await show(page, timeline, { state: 'idle' });
    await page.goto('/work-items/W-3');
    const draft = rowsOf(page, 'drafting').filter({ hasText: 'published' });
    const proof = rowsOf(page, 'proofreading').filter({ hasText: 'approved' });
    await expectOnlyLines(proof, 'third', 2);

    // When the hash changes, by a link and by the address.
    await expect(jump(page)).toBeVisible();
    await jump(page).click();
    await expectWhole(proof, 'third');
    await expect(proof).toBeInViewport();
    const latest = page.url();
    expect(new URL(latest).hash).toMatch(/^#./);
    await expectOnlyLines(draft, 'second', 2);
    const address = await addressOf(page, 'drafting');
    await page.evaluate((hash) => {
      window.location.hash = hash;
    }, address);
    await expectWhole(draft, 'second');
    await expect(draft).toBeInViewport();

    // And on loading, which has the entry only after the page.
    for (const [url, row, name] of [
      [latest, proof, 'third'],
      [`/work-items/W-3${address}`, draft, 'second'],
    ] as const) {
      await page.goto('about:blank');
      await page.goto(url);
      await expectWhole(row, name);
      await expect(row).toBeInViewport();
      await expectOnlyLines(rowsOf(page, 'drafting').first(), 'first', 2);
    }
  });
}

test('handoff-report-stands-once', async ({ page }) => {
  const output: Schemas['TimelineEntry'] = {
    kind: 'stage_output',
    at: minute(34),
    author: writer,
    stage: 'drafting',
    outcome: 'blocked',
    text: 'The notes of the writer.',
  };
  const [started, outcome, ended] = run('drafting', { from: 0, to: 34, outcome: 'blocked', text: long('first') });
  if (!started || !outcome || !ended) {
    throw new Error('a run has a start, an outcome, and an end');
  }
  await show(
    page,
    [
      attempt(1, 0),
      started,
      outcome,
      output,
      ended,
      handoff(1, 34, blocked, `Stage drafting declared blocked: ${long('first')}`),
    ],
    { state: 'human_handoff' },
  );
  await page.goto('/work-items/W-3');
  const timeline = timelineOf(page);
  const stopped = timeline.getByRole('article').filter({ hasText: /human handoff/i });
  await expect(stopped).toHaveCount(1);
  await expect(stopped).toContainText(blocked);
  await expect(stopped).not.toContainText('declared blocked');
  await expect(stopped).not.toContainText('first1');
  await expectOnlyLines(timeline, 'first', 2);
  await toggleIn(rowsOf(page, 'drafting').filter({ hasText: 'first1' })).click();
  await expectWhole(timeline, 'first');
});

for (const { what, before, cause, text, outcome } of [
  {
    what: 'an agent that ended without an outcome',
    before: run('drafting', { from: 0, to: 34 }),
    cause: 'The run of the agent failed.',
    text: 'The process ended with the code 137.',
  },
  {
    what: 'an outcome without a report',
    before: run('drafting', { from: 0, to: 34, outcome: 'failed' }),
    cause: 'A Stage ran as often as its limit allows.',
    text: 'The Stage used up its runs.',
    outcome: 'failed',
  },
  {
    what: 'an effect that failed after the report',
    before: run('drafting', { from: 0, to: 34, outcome: 'published', text: 'Wrote the farewell.' }),
    cause: 'An action of the Workflow failed for good.',
    text: 'The effect failed after 5 tries.',
    outcome: 'published',
  },
]) {
  test(`handoff-without-report-tells-why, after ${what}`, async ({ page }) => {
    await show(page, [attempt(1, 0), ...before, handoff(1, 34, cause, text)], { state: 'human_handoff' });
    await page.goto('/work-items/W-3');
    const stopped = timelineOf(page)
      .getByRole('article')
      .filter({ hasText: /human handoff/i });
    await expect(stopped).toHaveCount(1);
    await expect(stopped).toContainText(cause);
    await expect(stopped.getByText(text)).toBeVisible();

    // The run says how it went, and no outcome that nobody declared.
    const row = rowsOf(page, 'drafting');
    await expect(row).toHaveCount(1);
    await expect(row).toContainText('34 min');
    if (outcome) {
      await expect(row).toContainText(outcome);
    } else {
      await expect(row).not.toContainText(/blocked|published|passed|undefined/);
    }
  });
}

test('an update leaves a row open and what a person reads in its place', async ({ page, events }) => {
  const talk = Array.from({ length: 12 }, (_, index) => remark(35 + index, `Remark ${index + 1}.\n\nAnd more.`));
  const drafted = [attempt(1, 0), ...run('drafting', { from: 0, to: 34, outcome: 'published', text: long('first') })];
  const checked = run('ci', { from: 50, to: 60, outcome: 'passed' });
  const proofread = { from: 60, to: 70, outcome: 'approved', text: long('second') };
  const later = run('proofreading', { from: 60 });
  for (const viewport of [desktop, phone]) {
    await page.setViewportSize(viewport);
    await show(page, [...drafted, ...talk, ...checked, ...later], { active_stage: 'proofreading' });
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    const row = rowsOf(page, 'drafting').filter({ hasText: 'published' });
    await expectOnlyLines(row, 'first', 2);
    await toggleIn(row).click();
    await expectWhole(row, 'first');
    const reads = row.getByText(words('first', 10, 141)).filter({ visible: true });
    // What comes before the row is above the window then.
    await reads.evaluate((paragraph) => paragraph.scrollIntoView({ block: 'start' }));
    const top = () => reads.evaluate((paragraph) => Math.round(paragraph.getBoundingClientRect().top));
    const before = await top();
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);

    // A remark of before the work comes late, one more run ended, and another one began.
    await show(
      page,
      [
        remark(-5, `Said late.\n\n${long('late')}`),
        ...drafted,
        ...talk,
        ...checked,
        ...run('proofreading', proofread),
        ...run('merging', { from: 70 }),
      ],
      { active_stage: 'merging', title: 'Add a goodbye' },
    );
    await events.changed('W-3');
    await expect(page.getByRole('heading', { level: 1 })).toContainText('Add a goodbye');
    await expect(timelineOf(page).getByText('Said late.')).toBeAttached();
    await expectWhole(row, 'first');
    expect(Math.abs((await top()) - before), 'how far the text moved that the person reads').toBeLessThanOrEqual(2);
    // What is new is there as what was, and closed.
    await expectOnlyLines(rowsOf(page, 'proofreading'), 'second', 2);
    await expect(rowsOf(page, 'merging')).toHaveCount(1);
  }
});
