import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { phone } from './appShell';
import { contrasts } from './contrast';
import { test } from './events';
import {
  ann,
  attempt,
  desktop,
  expectFits,
  expectOnlyLines,
  expectWhole,
  long,
  minute,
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

// Slice D4 of the redesign, what the page of a Work Item says around its timeline: the header with the strip of Stages,
// the description, and the side column (RD-6, RD-8, RD-13, RD-14; redesign plan section 3.3). timeline.spec.ts covers
// the timeline, and actions.spec.ts, answering.spec.ts, and their neighbours what a person does on the page.

/** Six runs in two Attempts, the last of which goes on since minute 100. */
const runs: Schemas['TimelineEntry'][] = [
  attempt(1, 0),
  ...run('drafting', { from: 0, to: 34, outcome: 'blocked', text: long('first') }),
  { kind: 'human_handoff', at: minute(34), attempt: 1, cause: 'The agent is blocked and needs a person.' },
  attempt(2, 50),
  ...run('drafting', { from: 50, to: 73, outcome: 'published', text: long('second') }),
  ...run('ci', { from: 73, to: 77, outcome: 'failed' }),
  ...run('drafting', { from: 77, to: 90, outcome: 'repaired', text: long('third') }),
  ...run('ci', { from: 90, to: 100, outcome: 'passed' }),
  ...run('proofreading', { from: 100 }),
];
const works: Partial<Schemas['WorkItem']> = { active_stage: 'proofreading' };

/** The words that end the sentence in the header while nobody has to do anything. */
const nothing = 'Nothing needs you now.';
/** The sentence in the header that says what goes on, with these words before the last ones. */
const calm = (page: Page, what = /\w/) =>
  page.getByRole('main').getByText(new RegExp(`${what.source}.*Nothing needs you now\\.$`, 's'));

/** Checks that the header says what goes on, and that nobody has to do anything, where a person looks first. */
async function expectCalm(page: Page, what?: RegExp): Promise<void> {
  await expect(calm(page, what)).toBeInViewport({ ratio: 1 });
  await expect(page.getByText(nothing)).toHaveCount(1);
}

const strip = (page: Page) => page.getByRole('main').getByRole('list', { name: /stages/i });
const earlier = (page: Page) => page.getByRole('main').getByRole('link', { name: /earlier/i });
/** The Stages of the strip. The link to the earlier ones may be an item of the list, too. */
const steps = (page: Page) =>
  strip(page)
    .getByRole('listitem')
    .filter({ hasNotText: /earlier/i });

/** Checks that the strip has these steps alone, each with its words, and marks the one that goes on. */
async function expectSteps(page: Page, ...wanted: RegExp[]): Promise<void> {
  await expect(steps(page)).toHaveText(wanted);
  const current = strip(page).locator('[aria-current]:not([aria-current="false"])');
  await expect(current, 'the marked steps').toHaveCount(1);
  const last = steps(page).last();
  await expect(last.and(current).or(last.locator(current)), 'the mark of the last step').toHaveCount(1);
}

for (const [size, viewport] of sizes) {
  test.describe(`on a ${size}`, () => {
    test.use({ viewport });

    test('working-agent-needs-nothing: the header says what the agent does', async ({ page, events }) => {
      events.runs({
        work_item: 'W-3',
        stage: 'proofreading',
        tool: { name: 'read_guide', status: 'running' },
        steps_used: 7,
        step_limit: 40,
      });
      const title = 'Say goodbye to first-time contributors when their change is merged, in every language';
      await answer(page, { pages: [pageOf({ ...works, title }, runs, { description: long('text') })] });
      await page.goto('/work-items/W-3');
      await expectCalm(page);
      // What the event stream tells about the agent stands there, too, and not only at the end of a phone.
      for (const text of [/read_guide/, /\b7\s*(of|\/)\s*40\b/, /Running/, /proofreading/]) {
        await expect
          .poll(
            async () =>
              (await placesOf(page.getByRole('main').getByText(text))).some(({ bottom }) => bottom <= viewport.height),
            `${text} at the top of the page`,
          )
          .toBe(true);
      }
      await expectFits(page);
    });

    test('working-agent-needs-nothing: while a Stage waits for CI', async ({ page }) => {
      await page.clock.install({ time: minute(104.5) });
      const waiting: Partial<Schemas['WorkItem']> = {
        active_stage: 'ci',
        stage_waits: { for: 'checks', since: minute(100) },
        change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
      };
      await answer(page, { pages: [pageOf(waiting, [attempt(1, 0), ...run('ci', { from: 100 })])] });
      await page.goto('/work-items/W-3');
      await expectCalm(page, /Waiting for CI, 4 min\b/);
      // The checks may be those of another Pull Request, or of the default branch.
      await expect(calm(page)).not.toHaveText(/Pull Request|Change Proposal/);
      await page.clock.runFor(2 * 60_000);
      await expectCalm(page, /Waiting for CI, 6 min\b/);

      // Omnigrex did not always record when a Stage started.
      await answer(page, { pages: [pageOf({ ...waiting, stage_waits: { for: 'checks' } })] });
      await page.goto('/work-items/W-3');
      await expectCalm(page, /Waiting for CI\b/);
      await expect(calm(page)).not.toHaveText(/NaN|undefined|Invalid|\bmin\b/);
    });

    test('working-agent-needs-nothing: while a Stage waits for a free agent', async ({ page }) => {
      await page.clock.install({ time: minute(104.5) });
      const waiting = { ...works, stage_waits: { for: 'free_agent', since: minute(100) } } as const;
      await answer(page, { pages: [pageOf(waiting, runs)] });
      await page.goto('/work-items/W-3');
      await expectCalm(page, /([Ff]ree agent|agents are busy)/);
      await expect(calm(page)).not.toHaveText(/\bCI\b/);
    });
  });
}

test('working-agent-needs-nothing: once a question round is answered, and not before', async ({ page, events }) => {
  const asks = (open?: boolean): Schemas['TimelineEntry'][] => [
    attempt(1, 0),
    ...run('drafting', { from: 0 }),
    {
      kind: 'question_round',
      at: minute(5),
      author: writer,
      reference: 'R1',
      open,
      questions: [{ id: 'q', text: 'Which tone?' }],
    },
  ];
  const given: Schemas['TimelineEntry'] = {
    kind: 'answer',
    at: minute(9),
    author: ann,
    reference: 'A1',
    target: 'R1',
    answers: [{ question: 'q', text: 'A warm one.' }],
  };
  const waits: Partial<Schemas['WorkItem']> = { state: 'waiting_for_input', active_stage: 'drafting' };
  await answer(page, { pages: [pageOf(waits, asks(true))] });
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'Send answers' })).toBeVisible();
  await expect.poll(events.open).toBe(1);
  await expect(page.getByText(nothing)).toHaveCount(0);

  // The Work Item keeps its state until its agent goes on.
  await answer(page, { pages: [pageOf(waits, [...asks(), given])] });
  await events.changed('W-3');
  await expect(page.getByText('A warm one.')).toBeVisible();
  await expectCalm(page);

  // After the merge no agent goes on with the answer, so a person closes the Work Item.
  await answer(page, { pages: [pageOf({ ...waits, title: 'Merged', merged: true }, [...asks(), given])] });
  await events.changed('W-3');
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Merged');
  await expect(page.getByText(nothing)).toHaveCount(0);
});

test('working-agent-needs-nothing: the header does not say so when a person has to act', async ({ page, events }) => {
  const proposal = { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' };
  await answer(page, { pages: [pageOf(works, runs)] });
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  await expectCalm(page);

  const [idle, handoff, completed] = ['idle', 'human_handoff', 'completed'] as const;
  const ended = [attempt(1, 0), ...run('drafting', { from: 0, to: 34, outcome: 'published', text: 'Wrote it.' })];
  const stopped: Schemas['TimelineEntry'] = { kind: 'human_handoff', at: minute(34), attempt: 1, cause: 'It failed.' };
  for (const [title, shown] of Object.entries({
    'Choose how to go on': pageOf({ state: idle }, ended),
    'Take over': pageOf({ state: handoff }, [...ended, stopped]),
    'Merge it': pageOf({ state: completed, change_proposal: proposal }, ended, { after_merge: 'closes' }),
    'Close it': pageOf({ state: idle, change_proposal: proposal, merged: true }, ended),
    'Start it': pageOf({ state: 'not_started', workflow: undefined, started_at: undefined }),
  })) {
    await answer(page, { pages: [{ ...shown, work_item: { ...shown.work_item, title } }] });
    await events.changed('W-3');
    await expect(page.getByRole('heading', { level: 1 })).toContainText(title);
    await expect(page.getByText(nothing), title).toHaveCount(0);
  }
});

/** Checks that the link to the earlier runs leads to one of the runs that the strip leaves out. */
async function expectLeadsToEarlier(page: Page, left: Locator[]): Promise<void> {
  await earlier(page).click();
  const inView = async (row: Locator) =>
    row.evaluate((element) => {
      const { top, bottom } = element.getBoundingClientRect();
      return bottom > 0 && top < window.innerHeight;
    });
  await expect
    .poll(async () => (await Promise.all(left.map(inView))).includes(true), 'whether an earlier run is in view')
    .toBe(true);
}

test('strip-shows-latest-steps: the latest four, and a link to the earlier ones', async ({ page }) => {
  await page.setViewportSize(desktop);
  await answer(page, { pages: [pageOf(works, runs, { description: long('text') })] });
  await page.goto('/work-items/W-3');
  await expectSteps(page, /ci.*failed/s, /drafting.*repaired/s, /ci.*passed/s, /proofreading/);
  await expect(strip(page)).toBeInViewport({ ratio: 1 });
  await expectFits(page);
  await expectLeadsToEarlier(page, [rowsOf(page, 'drafting').nth(0), rowsOf(page, 'drafting').nth(1)]);
});

test('strip-shows-latest-steps: the latest two on a phone', async ({ page }) => {
  await page.setViewportSize(phone);
  // A long name has its place, too.
  const named = runs.map((entry) =>
    entry.stage === 'proofreading' ? { ...entry, stage: 'thorough_proofreading_of_guides' } : entry,
  );
  await answer(page, { pages: [pageOf({ active_stage: 'thorough_proofreading_of_guides' }, named)] });
  await page.goto('/work-items/W-3');
  await expectSteps(page, /ci.*passed/s, /thorough_proofreading_of_guides/);
  for (const step of await steps(page).all()) {
    await expect(step).toBeInViewport({ ratio: 1 });
  }
  await expectFits(page);
  await expectLeadsToEarlier(page, [
    rowsOf(page, 'drafting').nth(0),
    rowsOf(page, 'drafting').nth(1),
    rowsOf(page, 'drafting').nth(2),
    rowsOf(page, 'ci').nth(0),
  ]);
});

test('strip-shows-latest-steps: as the work goes on, without a Stage that is still to come', async ({
  page,
  events,
}) => {
  await page.setViewportSize(desktop);
  const drafted = run('drafting', { from: 0, to: 34, outcome: 'published', text: 'Wrote it.' });
  const asks: Schemas['TimelineEntry'] = {
    kind: 'question_round',
    at: minute(5),
    author: writer,
    reference: 'R1',
    open: true,
    questions: [{ id: 'q', text: 'Which tone?' }],
  };
  const shows = (stage: string, timeline: Schemas['TimelineEntry'][], state: Schemas['WorkItemState'] = 'running') =>
    answer(page, { pages: [pageOf({ active_stage: stage, state }, [attempt(1, 0), ...timeline])] });
  // A Stage that waits for a person is the one where the work is.
  await shows('drafting', [...run('drafting', { from: 0 }), asks], 'waiting_for_input');
  await page.goto('/work-items/W-3');
  await expectSteps(page, /drafting/);
  await expect.poll(events.open).toBe(1);

  await shows('ci', [...drafted, ...run('ci', { from: 34 })]);
  await events.changed('W-3');
  await expectSteps(page, /drafting.*published/s, /ci/);

  const passed = run('ci', { from: 34, to: 40, outcome: 'passed' });
  await shows('proofreading', [...drafted, ...passed, ...run('proofreading', { from: 40 })]);
  await events.changed('W-3');
  await expectSteps(page, /drafting.*published/s, /ci.*passed/s, /proofreading/);
  await expect(earlier(page)).toHaveCount(0);

  // On a phone the same three have an earlier one.
  await page.setViewportSize(phone);
  await expectSteps(page, /ci.*passed/s, /proofreading/);
  await expect(earlier(page)).toBeVisible();
});

const description = (page: Page) =>
  toggleIn(page.getByRole('main')).and(
    page.getByRole('button', { name: /description/i }).or(page.locator('summary', { hasText: /description/i })),
  );

for (const [size, viewport] of sizes) {
  test(`the description is open until a Workflow was started, and then its first line, on a ${size}`, async ({
    page,
    events,
  }) => {
    await page.setViewportSize(viewport);
    const main = page.getByRole('main');
    const started = { description: long('text') };
    await answer(page, {
      pages: [pageOf({ state: 'not_started', workflow: undefined, started_at: undefined }, [], started)],
    });
    await page.goto('/work-items/W-3');
    await expectWhole(main, 'text');

    await answer(page, { pages: [pageOf(works, runs, started)] });
    await page.goto('/work-items/W-3');
    await expectOnlyLines(main, 'text', 1);
    await description(page).click();
    await expectWhole(main, 'text');
    await expect.poll(events.open).toBe(1);

    // It stays as the person left it.
    await answer(page, { pages: [pageOf({ ...works, title: 'Add a goodbye' }, runs, started)] });
    await events.changed('W-3');
    await expect(page.getByRole('heading', { level: 1 })).toContainText('Add a goodbye');
    await expectWhole(main, 'text');
    await description(page).press('Enter');
    await expectOnlyLines(main, 'text', 1);
    await description(page).press('Enter');
    await expectWhole(main, 'text');
    await expectFits(page);
  });
}

test('the side column has the facts, beside the timeline or last on a phone', async ({ page }) => {
  await page.clock.install({ time: minute(200) });
  const tokens = { input_tokens: 1200, output_tokens: 340, cache_read_tokens: 0, cache_write_tokens: 0 };
  const usage: Schemas['Usage'] = {
    ...tokens,
    cost: '4.2',
    models: [{ model: 'openai/gpt-6.1-sol', ...tokens, cost: '4.2' }],
  };
  const site = 'https://code.example/acme/widgets';
  const all = pageOf(
    { ...works, change_proposal: { name: 'Pull Request #7', url: `${site}/pull/7` }, ci_outcome: 'passed', usage },
    // The outcomes of the timeline do not have the words of the facts.
    [attempt(1, 0), ...run('drafting', { from: 0, to: 34, outcome: 'published', text: long('first') })],
    {
      // What mirrors a Work Item has the name that the provider gives it.
      mirror: { kind: 'Ticket', name: 'Ticket #12', url: `${site}/tickets/12` },
      plan_revisions: [
        { reference: 'P1', written_at: minute(10), published: false },
        { reference: 'P2', written_at: minute(20), published: true },
      ],
      stage_usage: [{ stage: 'drafting', usage }],
    },
  );
  await answer(page, { pages: [all] });
  await page.goto('/work-items/W-3');
  const main = page.getByRole('main');
  const facts: Record<string, Locator> = {
    Repository: main.getByText('acme/widgets', { exact: true }),
    Workflow: main.getByText('delivery', { exact: true }),
    'Change Proposal': main.getByRole('link', { name: 'Pull Request #7' }),
    CI: main.getByText('Passed', { exact: true }),
    Ticket: main.getByRole('link', { name: 'Ticket #12' }),
    'Plan revisions': main.getByRole('link', { name: /\bP2\b/ }),
    Usage: main.getByText('$4.20'),
    'the start': main.getByText(/\b3 h 20 min\b/),
  };
  for (const [size, viewport] of sizes) {
    await page.setViewportSize(viewport);
    await expect(timelineOf(page)).toBeVisible();
    const [timeline] = await placesOf(timelineOf(page));
    const [comment] = await placesOf(page.getByRole('textbox', { name: 'Comment' }));
    if (!timeline || !comment) {
      throw new Error('there is no timeline, or no field for a comment');
    }
    const inColumn = ({ left, top }: { left: number; top: number }) =>
      size === 'phone' ? top >= comment.bottom : left >= timeline.right;
    for (const [name, value] of Object.entries(facts)) {
      const places = await placesOf(value);
      expect(places.some(inColumn), `${name} in the side column on a ${size}`).toBe(true);
      if (name !== 'the start') {
        const names = await placesOf(main.getByText(new RegExp(`\\b${name}\\b`)));
        expect(names.some(inColumn), `the name ${name} in the side column on a ${size}`).toBe(true);
      }
    }
    await expectFits(page);
  }
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`what a person reads of a Work Item has contrast, and its controls room for a finger, ${colorScheme}`, async ({
    page,
  }) => {
    await page.emulateMedia({ colorScheme });
    const waiting = { active_stage: 'proofreading', stage_waits: { for: 'free_agent' } } as const;
    await answer(page, { pages: [pageOf(waiting, runs, { description: long('text') })] });
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      await page.goto('/work-items/W-3');
      await expect(steps(page).last()).toContainText('proofreading');
      const toggles = [description(page), toggleIn(rowsOf(page, 'drafting').first())];
      for (const toggle of toggles) {
        await toggle.click();
      }
      await expectWhole(rowsOf(page, 'drafting').first(), 'first');
      const { texts, light } = await contrasts(page, 'main, main *');
      const measured = texts.map(({ text }) => text).join(' ');
      for (const text of [nothing, 'proofreading', 'blocked', 'acme/widgets', words('first', 3)]) {
        expect(measured).toContain(text);
      }
      expect(
        texts.filter(({ contrast }) => contrast < 4.5),
        `the texts with too little contrast on a ${size}`,
      ).toEqual([]);
      expect(light, 'whether the text is darker than the page').toBe(colorScheme === 'light');
      if (size === 'phone') {
        for (const control of [...toggles, earlier(page), page.getByRole('link', { name: 'Jump to latest' })]) {
          const { height } = (await control.boundingBox()) ?? { height: 0 };
          expect(Math.round(height), `the height of ${control}`).toBeGreaterThanOrEqual(44);
        }
      }
    }
  });
}
