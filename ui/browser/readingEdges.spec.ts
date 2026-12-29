import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { phone } from './appShell';
import { test } from './events';
import {
  ann,
  attempt,
  desktop,
  expectOnlyLines,
  expectWhole,
  farewell,
  long,
  minute,
  omnigrex,
  pageOf,
  placesOf,
  rowsOf,
  run,
  timelineOf,
  toggleIn,
  writer,
} from './reading';

// The page of a Work Item where the work does not go straight on: what reading.spec.ts and timeline.spec.ts leave open.

const nothing = 'Nothing needs you now.';
const steps = (page: Page) => page.getByRole('list', { name: 'Stages so far' }).getByRole('listitem');
const marked = (page: Page) => page.locator('main [aria-current="step"]');
const latest = (page: Page) => page.getByRole('link', { name: 'Jump to latest' });

const show = (
  page: Page,
  workItem: Partial<Schemas['WorkItem']>,
  timeline: Schemas['TimelineEntry'][],
  more: Partial<Schemas['WorkItemPage']> = {},
) => answer(page, { pages: [pageOf(workItem, timeline, more)] });

const asks = (at: number, open?: boolean): Schemas['TimelineEntry'] => ({
  kind: 'question_round',
  at: minute(at),
  author: writer,
  reference: 'R1',
  open,
  questions: [{ id: 'q', text: 'Which tone?' }],
});
const answered = (at: number): Schemas['TimelineEntry'] => ({
  kind: 'answer',
  at: minute(at),
  author: ann,
  reference: 'A1',
  target: 'R1',
  answers: [{ question: 'q', text: 'A warm one.' }],
});
const declared = (at: number, outcome: string, text: string, outcome_kind?: string): Schemas['TimelineEntry'] => ({
  kind: 'outcome',
  at: minute(at),
  author: writer,
  stage: 'planning',
  outcome,
  outcome_kind,
  text,
});
const [planning] = run('planning', { from: 0 }) as [Schemas['TimelineEntry']];
const ended: Schemas['TimelineEntry'] = { kind: 'stage_ended', at: minute(20), stage: 'planning' };
/** A run that asked a person and then went on to its result. */
const planned = [
  attempt(1, 0),
  planning,
  asks(4),
  declared(5, 'needs_input', long('first'), 'needs_human_input'),
  answered(9),
  declared(20, 'planned', long('second'), 'plan_published'),
  ended,
];

const topOf = async (locator: Locator) => (await placesOf(locator))[0]?.top ?? Number.NaN;

test('"Jump to latest" opens the run that ended last, also when it started before other entries', async ({ page }) => {
  await page.setViewportSize(phone);
  await show(page, { state: 'idle' }, planned);
  await page.goto('/work-items/W-3');
  const row = rowsOf(page, 'planning');
  await expect(row).toBeVisible();
  expect(await topOf(row)).toBeLessThan(await topOf(timelineOf(page).getByText('A warm one.')));
  await latest(page).click();
  await expectWhole(row, 'second');
  await expect(row).toBeInViewport();

  // The same link does it again after a person closed the row.
  await toggleIn(row).click();
  await expectOnlyLines(row, 'second', 2);
  await latest(page).click();
  await expectWhole(row, 'second');
});

test('a run shows the beginning of its last report, and the texts of all with who declared what', async ({ page }) => {
  await page.setViewportSize(desktop);
  await show(page, { state: 'idle' }, planned);
  await page.goto('/work-items/W-3');
  const row = rowsOf(page, 'planning');
  await expectOnlyLines(row, 'second', 2);
  await expect(row).not.toContainText('needs_input');
  await expect(row.getByText('first1 ')).toHaveCount(0);
  await toggleIn(row).click();
  await expectWhole(row, 'first');
  await expectWhole(row, 'second');
  const [asked, wrote] = [/^writer agent declared needs_input, /, /^writer agent declared planned, /].map((text) =>
    row.getByText(text),
  ) as [Locator, Locator];
  expect(await topOf(asked)).toBeLessThan(await topOf(row.getByText('first1 ')));
  expect(await topOf(row.getByText('first1 '))).toBeLessThan(await topOf(wrote));
  expect(await topOf(wrote)).toBeLessThan(await topOf(row.getByText('second1 ')));
});

test('a run that ended without an outcome says so, also when it asked before', async ({ page }) => {
  await page.setViewportSize(desktop);
  const asked = [
    planning,
    asks(4),
    declared(5, 'needs_input', 'I need the tone.', 'needs_human_input'),
    answered(9),
    ended,
  ];
  await show(page, { state: 'human_handoff' }, [
    attempt(1, 0),
    ...run('drafting', { from: 0, to: 34 }),
    attempt(2, 0),
    ...asked,
  ]);
  await page.goto('/work-items/W-3');
  await expect(rowsOf(page, 'drafting')).toContainText('no outcome');
  await expect(rowsOf(page, 'planning')).toContainText('no outcome');
  await expect(rowsOf(page, 'planning')).not.toContainText('needs_input');
  await expect(steps(page).filter({ hasText: 'planning' })).toContainText('20 min, no outcome');
});

test('a run whose question a Human Handoff ended before an answer has no outcome', async ({ page }) => {
  await page.setViewportSize(desktop);
  const asked = [planning, asks(4), declared(5, 'needs_input', 'I need the tone.', 'needs_human_input'), ended];
  const failed = { ...stopped('The comment could not be written.'), at: minute(20) };
  await show(page, { state: 'human_handoff' }, [attempt(1, 0), ...asked, failed]);
  await page.goto('/work-items/W-3');
  await expect(rowsOf(page, 'planning')).toContainText('no outcome');
  await expect(rowsOf(page, 'planning')).not.toContainText('needs_input');
  await expect(steps(page).first()).toContainText('20 min, no outcome');
});

test('a text in the timeline keeps the bullets of its lists, and its headings go below the Attempt', async ({
  page,
}) => {
  const text = '# The tone\n\n- warm\n- plain';
  await show(page, {}, [attempt(1, 0), { kind: 'message', at: minute(3), author: ann, text }]);
  await page.goto('/work-items/W-3');
  await expect(timelineOf(page).getByRole('heading', { name: 'The tone', level: 4 })).toBeVisible();
  await expect(timelineOf(page).getByRole('list').filter({ hasText: 'warm' })).toHaveCSS('list-style-type', 'disc');
});

test('outcome colours follow kinds, not names, whoever declared them', async ({ page }) => {
  await page.setViewportSize(desktop);
  // Unit tests cover the mapping variants; here the browser checks the theme's
  // actual success, attention, and neutral colours with explicit API metadata.
  const outcomes = [
    { outcome: 'custom_publication', outcome_kind: 'change_proposal_published' },
    { outcome: 'custom_stop', outcome_kind: 'blocked' },
    { outcome: 'passed', outcome_kind: 'done' },
    { outcome: 'published' },
  ];
  // Without a text, Omnigrex declared it (reading.ts).
  const declaredBy = (who: string, from: number, text?: string) =>
    outcomes.flatMap(({ outcome, outcome_kind }, index) =>
      run(`${outcome}_${who}`, { from: from + index, to: from + index + 1, outcome, outcome_kind, text }),
    );
  await show(page, { state: 'idle' }, [
    attempt(1, 0),
    ...declaredBy('agent', 0, 'Did it.'),
    ...declaredBy('omnigrex', 10),
  ]);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('article')).toHaveCount(2 * outcomes.length);
  const colourOf = (text: Locator) => text.evaluate((element) => getComputedStyle(element).color);
  const quiet = await colourOf(rowsOf(page, 'passed_agent').getByText('1 min', { exact: true }));
  for (const who of ['agent', 'omnigrex']) {
    const [published, blocked, done, historical] = await Promise.all(
      outcomes.map(({ outcome }) => colourOf(rowsOf(page, `${outcome}_${who}`).getByText(outcome, { exact: true }))),
    );
    expect([done, historical], `neutral outcomes of ${who}`).toEqual([quiet, quiet]);
    expect(new Set([published, blocked, quiet]).size, `the colours of ${who}`).toBe(3);
  }
});

const stopped = (text?: string): Schemas['TimelineEntry'] => ({
  kind: 'human_handoff',
  at: minute(34),
  author: omnigrex,
  attempt: 1,
  cause: 'It failed.',
  text,
});
const drafted = [attempt(1, 0), ...run('drafting', { from: 0, to: 34, outcome: 'published', text: 'Wrote it.' })];

test('the strip ends with the Human Handoff, and marks nothing when nothing runs or waits', async ({ page }) => {
  await page.setViewportSize(desktop);
  await show(page, { state: 'human_handoff' }, [...drafted, stopped()]);
  await page.goto('/work-items/W-3');
  await expect(steps(page)).toHaveCount(2);
  await expect(marked(page)).toHaveCount(1);
  await expect(steps(page).last()).toHaveAttribute('aria-current', 'step');
  await expect(steps(page).last()).toContainText(/Human Handoff.*waits for you/s);

  // After the merge, no person can make an agent go on.
  await show(page, { state: 'human_handoff', merged: true }, [...drafted, stopped()]);
  await page.goto('/work-items/W-3');
  await expect(steps(page).last()).toContainText('Human Handoff');
  await expect(page.getByText('but resuming it does not continue it any more')).toBeVisible();
  await expect(marked(page)).toHaveCount(0);
  await expect(page.getByRole('main')).not.toContainText(/waits for (you|a person)/i);

  for (const state of ['idle', 'completed', 'closed'] as const) {
    await show(page, { state }, drafted);
    await page.goto('/work-items/W-3');
    await expect(steps(page)).toHaveCount(1);
    await expect(marked(page)).toHaveCount(0);
  }
});

test('the strip marks the active Stage, also when nothing tells its start', async ({ page }) => {
  await page.setViewportSize(desktop);
  await show(page, { active_stage: 'proofreading' }, drafted);
  await page.goto('/work-items/W-3');
  await expect(steps(page)).toHaveText([/drafting.*published/s, /proofreading.*runs or is queued/s]);
  await expect(steps(page).last()).toHaveAttribute('aria-current', 'step');
  await expect(marked(page)).toHaveCount(1);

  await page.clock.install({ time: minute(44.5) });
  const queued = { active_stage: 'proofreading', stage_waits: { for: 'free_agent', since: minute(40) } } as const;
  await show(page, queued, drafted);
  await page.goto('/work-items/W-3');
  await expect(marked(page)).toHaveText(/proofreading.*4 min, waits for a free agent/s);

  await show(page, { state: 'waiting_for_input', active_stage: 'proofreading' }, [...drafted, asks(40, true)]);
  await page.goto('/work-items/W-3');
  await expect(marked(page)).toHaveText(/proofreading.*waits for you/s);
});

test('a Work Item that waits says that its agent has the answer only when there is one', async ({ page }) => {
  const waits = { state: 'waiting_for_input', active_stage: 'planning' } as const;
  await show(page, waits, [attempt(1, 0), planning]);
  await page.goto('/work-items/W-3');
  await expect(page.getByText('An agent waits for an answer.')).toBeVisible();
  await expect(page.getByText(nothing)).toHaveCount(0);
  // How long the Stage runs is not how long it waits.
  await expect(marked(page)).toHaveText('planning waits for an answer');

  await show(page, waits, [attempt(1, 0), planning, asks(4, true)]);
  await page.goto('/work-items/W-3');
  await expect(marked(page)).toHaveText('planning waits for you');

  await show(page, waits, [attempt(1, 0), planning, asks(4), answered(9)]);
  await page.goto('/work-items/W-3');
  await expect(page.getByText(`The agent has its answer and goes on. ${nothing}`)).toBeVisible();
  // Home says the same of it.
  await expect(page.getByText('Question answered', { exact: true })).toBeVisible();
  await expect(page.getByText('Waiting for input')).toHaveCount(0);

  await show(page, { active_stage: 'planning' }, [attempt(1, 0), planning, asks(4), answered(9)]);
  await page.goto('/work-items/W-3');
  await expect(page.getByText('Running', { exact: true })).toBeVisible();
});

test('the header tells how the work goes on between two Stages', async ({ page }) => {
  // The last Stage has ended, and what the Workflow does after it is not done yet.
  await show(page, {}, drafted);
  await page.goto('/work-items/W-3');
  await expect(page.getByText(`The work is being completed. ${nothing}`)).toBeVisible();

  await show(page, { state: 'idle' }, drafted);
  await page.goto('/work-items/W-3');
  await expect(page.getByText(/^The Stage drafting ended with published .* ago\./)).toContainText(
    'until somebody, or a Work Item that this one started, starts the next Stage.',
  );
});

test('the description is open while no Workflow was ever started, also when the Work Item is closed', async ({
  page,
}) => {
  const never = { workflow: undefined, started_at: undefined };
  const description = page.getByRole('region', { name: 'Description' });
  for (const state of ['closed', 'dormant'] as const) {
    await show(page, { ...never, state }, [], { description: long('text') });
    await page.goto('/work-items/W-3');
    await expectWhole(description, 'text');
    await show(page, { ...farewell, state }, drafted, { description: long('text') });
    await page.goto('/work-items/W-3');
    await expectOnlyLines(description, 'text', 1);
  }
});

test('the strip has as many steps as have room, and the link says how many there are before them', async ({ page }) => {
  const stages = ['one', 'two', 'three', 'four', 'five', 'six'];
  const timeline = stages.flatMap((stage, index) =>
    run(stage, { from: index, to: index + 1, outcome: 'published', text: `Did ${stage}.` }),
  );
  await show(page, { state: 'idle' }, [attempt(1, 0), ...timeline]);
  for (const [width, count] of [
    [390, 2],
    // The navigation takes a part of the window from here on.
    [768, 2],
    [1024, 4],
    [1440, 4],
  ] as const) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/work-items/W-3');
    const shown = steps(page).filter({ visible: true });
    await expect(shown).toHaveCount(count);
    for (const { left, right } of await placesOf(shown)) {
      expect(right - left, `the width of a step at ${width}`).toBeGreaterThan(130);
    }
    const link = page.getByRole('link', { name: /earlier/ });
    await expect(link).toHaveText(`${stages.length - count} earlier`);
    await link.click();
    // The last one that the strip leaves out.
    await expect(page.locator(':target')).toContainText(stages[stages.length - count - 1] as string);
    await expect(page.locator(':target')).toBeInViewport();
  }
});

test.describe('with a finger', () => {
  test.use({ hasTouch: true, isMobile: true });

  const site = 'https://code.example/acme/widgets';
  const waits = {
    state: 'waiting_for_input',
    active_stage: 'planning',
    change_proposal: { name: 'Pull Request #7', url: `${site}/pull/7` },
  } as const;
  const tokens = { input_tokens: 100, output_tokens: 20, cache_read_tokens: 0, cache_write_tokens: 0 };
  const said = { kind: 'message', at: minute(3), author: ann, text: 'Hello.', url: `${site}/issues/5#c1` } as const;
  const wrote = { ...declared(2, 'planned', 'Wrote it.'), kind: 'stage_output', plan_revision: 'P1' } as const;

  // One that is held sideways or a tablet is as wide as a window.
  for (const viewport of [phone, { width: 844, height: 390 }, { width: 1280, height: 800 }]) {
    test(`every control outside of a text is high enough to hit, ${viewport.width} wide`, async ({ page }) => {
      await page.setViewportSize(viewport);
      const done = ['one', 'two', 'three', 'four', 'five'].flatMap((stage) =>
        run(stage, { from: 0, to: 0, outcome: 'published', text: 'Did it.' }),
      );
      await show(
        page,
        { ...waits, usage: { ...tokens, cost: '4.2', models: [] } },
        [attempt(1, 0), ...done, planning, wrote, said, asks(4, true)],
        {
          mirror: { kind: 'Ticket', name: 'Ticket #5', url: `${site}/issues/5` },
          plan_revisions: [{ reference: 'P1', written_at: minute(2), published: true }],
        },
      );
      await page.goto('/work-items/W-3');
      const main = page.getByRole('main');
      for (const name of ['Home', /earlier/, 'Answer R1', 'Pull Request #7', 'Ticket #5', 'Plan P1', 'Original']) {
        await expect(main.getByRole('link', { name, exact: true }).filter({ visible: true })).toHaveCount(1);
      }
      const low = await main.locator('a, button, summary').evaluateAll((controls) =>
        controls
          .filter((control) => control.checkVisibility())
          .map((control) => ({
            name: control.textContent,
            height: Math.round(control.getBoundingClientRect().height),
          }))
          .filter(({ height }) => height < 44),
      );
      expect(low, 'the controls lower than 44 pixels').toEqual([]);
    });
  }
});
