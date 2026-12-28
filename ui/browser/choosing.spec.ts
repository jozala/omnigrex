import type { Page } from '@playwright/test';
import {
  accepted,
  buttonOf,
  close,
  column,
  commit,
  declared,
  expectDraft,
  expectNoPanel,
  expectPanel,
  fieldOf,
  main,
  noResume,
  panel,
  type Shown,
  sendOf,
  shows,
} from './acting';
import { answerWrites, expect, type Schemas } from './api';
import { test } from './events';
import {
  attempt,
  expectFits,
  expectOnlyLines,
  expectWhole,
  long,
  minute,
  run,
  sizes,
  toggleIn,
  writer,
} from './reading';

// Slice D5 of the redesign, the choice how to go on that the page of an idle Work Item offers (RD-15; redesign plan section
// 3.3). needsYou.spec.ts covers what all panels "Needs you" have in common.

const heading = 'Choose how to go on';
const planned = [attempt(1, 0), ...run('planning', { from: 0, to: 34, outcome: 'planned', text: long('report') })];

/** What a person can choose, in an order that no name and no kind of text gives. */
const replan = declared('replan', { input: 'optional' });
const implement = declared('implement');
const translate = declared('translate', { input: 'required' });
const chosen = [replan, implement, translate].map(({ name = '' }) => name);

const idle = (list: Shown['list'], timeline = planned, more?: Shown['more']): Shown => ({
  item: { state: 'idle' },
  timeline,
  more,
  list,
});
const running: Shown = {
  item: { state: 'running', active_stage: 'development', title: 'It goes on' },
  timeline: [...planned, ...run('development', { from: 40 })],
};

const addNote = (page: Page) => panel(page).getByRole('button', { name: /add a note/i });

for (const [size, viewport] of sizes) {
  test.describe(`on a ${size}`, () => {
    test.use({ viewport });

    test('choice-made-from-panel', async ({ page }) => {
      await shows(page, idle({ actions: [replan, implement, translate, noResume, close] }));
      const writes = await answerWrites(page, accepted);
      await page.goto('/work-items/W-3');
      await expectPanel(page, heading);
      // What finished, with who did it, and what they reported.
      await expect(panel(page)).toContainText('planning');
      await expect(panel(page)).toContainText('writer');
      await expectOnlyLines(panel(page), 'report', 2);
      await toggleIn(panel(page)).click();
      await expectWhole(panel(page), 'report');

      // Each action has its description and its button, in the order of the API.
      const names = await panel(page).getByRole('button').allInnerTexts();
      expect(names.map((name) => name.trim()).filter((name) => chosen.includes(name))).toEqual(chosen);
      const looks = [];
      for (const name of chosen) {
        await expect(panel(page).getByText(`This is what ${name} does.`)).toBeVisible();
        looks.push(
          await buttonOf(panel(page), name).evaluate((button) => {
            const { backgroundColor, borderTopColor, color, fontSize, fontWeight } = getComputedStyle(button);
            return { backgroundColor, borderTopColor, color, fontSize, fontWeight };
          }),
        );
      }
      expect(looks, 'the looks of the buttons').toEqual(Array(chosen.length).fill(looks[0]));
      await expect(panel(page), 'no action is the usual one').not.toContainText(/usual|recommended|default/i);
      // None of them stands in the side column again.
      await expect(buttonOf(column(page), 'Close')).toBeVisible();
      for (const name of chosen) {
        await expect(buttonOf(main(page), name), `the buttons of ${name}`).toHaveCount(1);
      }
      await expectFits(page);

      // A required text has its field open, an optional one is opened, and an action without one has none.
      await expect(fieldOf(panel(page), 'translate')).toBeVisible();
      await expect(panel(page).getByRole('textbox')).toHaveCount(1);
      await expect(addNote(page)).toHaveCount(1);
      await addNote(page).press('Enter');
      await expect(fieldOf(panel(page), 'replan')).toBeFocused();
      await expect(panel(page).getByRole('textbox')).toHaveCount(2);
      await page.keyboard.type('Leave the *licence* out.');
      expect(writes, 'what was sent before the click').toEqual([]);
      await expectFits(page);

      await shows(page, running);
      await buttonOf(panel(page), 'replan').click();
      await expect
        .poll(() => writes)
        .toEqual([
          { path: '/api/work-items/W-3/actions/replan', key: 'replan-1', body: { text: 'Leave the *licence* out.' } },
        ]);
      await expect(page.getByRole('heading', { level: 1 })).toContainText('It goes on');
      await expectNoPanel(page);
      await expect(page.getByText('Nothing needs you now.')).toHaveCount(1);
    });
  });
}

test('choice-made-from-panel: with one click, and never without a text that it requires', async ({ page }) => {
  await shows(page, idle({ actions: [implement, translate, replan, close] }));
  const writes = await answerWrites(page, accepted, accepted, accepted);
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  await buttonOf(panel(page), 'implement').click();
  await expect.poll(() => writes.length).toBe(1);
  await buttonOf(panel(page), 'replan').click();
  await expect.poll(() => writes.length, 'a note is optional').toBe(2);

  await fieldOf(panel(page), 'translate').fill('  ');
  // The button may be disabled as long as the text is missing.
  await buttonOf(panel(page), 'translate').click({ force: true });
  await fieldOf(panel(page), 'translate').fill('Into Polish.');
  await buttonOf(panel(page), 'translate').click();
  await expect
    .poll(() => writes)
    .toEqual([
      { path: '/api/work-items/W-3/actions/implement', key: 'implement-1', body: {} },
      { path: '/api/work-items/W-3/actions/replan', key: 'replan-1', body: {} },
      { path: '/api/work-items/W-3/actions/translate', key: 'translate-1', body: { text: 'Into Polish.' } },
    ]);
});

test('choice-made-from-panel: after a Stage that has no agent and no report', async ({ page }) => {
  await shows(
    page,
    idle({ actions: [implement, close] }, [...planned, ...run('checks', { from: 34, to: 40, outcome: 'failed' })]),
  );
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  await expect(panel(page)).toContainText('checks');
  await expect(panel(page)).toContainText('failed');
  // Nothing of the Stage before it, which had an agent.
  await expect(panel(page)).not.toContainText(/planning|writer|report1|undefined|null/);
  await expect(buttonOf(panel(page), 'implement')).toBeEnabled();
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`choice-warns-before-the-click, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    const warning = 'the Stage `planning` used up its runs in this Attempt, so this moves the work to Human Handoff.';
    const note = 'the Stage `development` starts once the Stage `planning` has ended, unless the work ends first.';
    await shows(page, idle({ actions: [{ ...replan, warning }, { ...implement, note }, declared('publish'), close] }));
    const writes = await answerWrites(page);
    await page.goto('/work-items/W-3');
    await expectPanel(page, heading);
    for (const [name, says] of [
      ['replan', warning],
      ['implement', note],
    ] as const) {
      const words = says.replaceAll('`', '');
      // It is seen without a click, and a screen reader says it with the button.
      await expect(panel(page).getByText(words)).toBeVisible();
      await expect(buttonOf(panel(page), name)).toHaveAccessibleDescription(new RegExp(words.replaceAll('.', '\\.')));
      await expect(buttonOf(panel(page), name)).toBeEnabled();
    }
    await expect(buttonOf(panel(page), 'publish')).not.toHaveAccessibleDescription(/used up|once the Stage/);
    const colours = await Promise.all(
      ['replan', 'implement', 'publish'].map((name) =>
        buttonOf(panel(page), name).evaluate((button) => getComputedStyle(button).backgroundColor),
      ),
    );
    expect(new Set(colours).size, 'the colours of the buttons').toBe(1);
    expect(writes).toEqual([]);
  });
}

test('plan-reachable-from-choice', async ({ page }) => {
  const plan = (stage: string, revision: string, at: number): Schemas['TimelineEntry'] => ({
    kind: 'stage_output',
    at: minute(at),
    author: writer,
    stage,
    outcome: 'planned',
    plan_revision: revision,
  });
  const revisions = ['P1', 'P2'].map((reference, index) => ({
    reference,
    written_at: minute(index),
    published: false,
  }));
  const [first, second] = [
    [
      attempt(1, 0),
      ...run('planning', { from: 0, to: 20, outcome: 'planned', text: 'A first plan.' }),
      plan('planning', 'P1', 20),
    ],
    [...run('planning', { from: 30, to: 50, outcome: 'planned', text: 'A better plan.' }), plan('planning', 'P2', 50)],
  ];
  const readPlan = panel(page).getByRole('link', { name: 'Read the plan' });
  await shows(page, idle({ actions: [implement, close] }, [...first, ...second], { plan_revisions: revisions }));
  await page.route('**/api/work-items/W-3/plan-revisions/P2', (route) =>
    route.fulfill({ json: { reference: 'P2', text: 'Say goodbye *twice*.' } satisfies Schemas['PlanText'] }),
  );
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  await readPlan.click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Plan P2');
  await expect(page.getByText('Say goodbye twice.')).toBeVisible();

  // A plan that an earlier outcome wrote is not that of the choice.
  const checked = run('review', { from: 60, to: 70, outcome: 'refused', text: 'It is too short.' });
  await shows(
    page,
    idle({ actions: [implement, close] }, [...first, ...second, ...checked], { plan_revisions: revisions }),
  );
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  await expect(panel(page)).toContainText('It is too short.');
  await expect(readPlan).toHaveCount(0);
});

test.describe('no-possible-action-tells-why', () => {
  const [spent, early] = ['the Stage `planning` used up its runs.', 'the plan has to be approved first.'];
  const impossible = [
    { ...replan, admissible: false, reason: spent },
    { ...implement, admissible: false, reason: early },
  ];
  const nothingStarts = {
    verdict: 'approved',
    reason: 'the Workflow starts nothing for a Review that approves.',
  } as const;
  const review = (...starts: Schemas['ReviewStart'][]) => ({ review_commit: commit, review_starts: starts });
  // Which words head a panel without a choice is open, but it says what finished all the same.
  const giveReview = (page: Page) => panel(page).getByRole('button', { name: 'Give a Review' });

  for (const { what, list, reasons, reviews, closes } of [
    {
      what: 'a Review does something',
      list: {
        actions: [...impossible, close],
        ...review(nothingStarts, { verdict: 'changes_requested', stage: 'fix' }),
      },
      reasons: [spent, early],
      reviews: true,
      closes: false,
    },
    {
      what: 'no Review does anything',
      list: { actions: [...impossible, close], ...review(nothingStarts) },
      reasons: [spent, early],
      reviews: false,
      closes: false,
    },
    {
      what: 'the Workflow declares no action, and a Review does something',
      // It moves the work without a Stage.
      list: { actions: [close], ...review({ verdict: 'changes_requested', warning: 'this stops the work.' }) },
      reasons: [],
      reviews: true,
      closes: false,
    },
    {
      what: 'the Workflow declares no action, and no Review does anything',
      list: { actions: [close], ...review(nothingStarts) },
      reasons: [],
      reviews: false,
      closes: true,
    },
    {
      what: 'the Workflow declares no action, and there is nothing to review',
      list: { actions: [close] },
      reasons: [],
      reviews: false,
      closes: true,
    },
    {
      what: 'nobody can tell the actions of the Workflow',
      list: { actions: [close], unavailable: 'the Code Host cannot be reached now. Try again later.' },
      reasons: ['the Code Host cannot be reached now. Try again later.'],
      reviews: false,
      closes: false,
    },
  ] as { what: string; list: Schemas['ActionList']; reasons: string[]; reviews: boolean; closes: boolean }[]) {
    test(what, async ({ page }) => {
      await shows(page, idle(list));
      const writes = await answerWrites(page);
      await page.goto('/work-items/W-3');
      await expectPanel(page, /\w/);
      await expect(panel(page), 'what finished').toContainText('planning');
      await expect(column(page).getByRole('button', { name: 'Close', exact: true })).toBeVisible();
      for (const reason of reasons) {
        await expect(panel(page).getByText(reason.replaceAll('`', ''))).toBeVisible();
      }
      await expect(panel(page)).toContainText(/\b(no|none|nothing|not|cannot)\b/i, { useInnerText: true });
      await expect(giveReview(page)).toHaveCount(reviews ? 1 : 0);
      if (closes) {
        await expect(panel(page)).toContainText(/\bclose\b/i, { useInnerText: true });
      } else {
        await expect(panel(page)).not.toContainText(/\bclose\b/i, { useInnerText: true });
      }
      for (const name of chosen) {
        await expect(buttonOf(main(page), name).and(page.locator(':enabled'))).toHaveCount(0);
      }
      if (reviews) {
        await giveReview(page).click();
        await expect(page.getByRole('dialog').getByRole('radio')).toHaveCount(3);
      }
      expect(writes).toEqual([]);
    });
  }

  test('not while the actions load or could not be read', async ({ page }) => {
    await shows(page, idle({ unreachable: 'It failed in Omnigrex.' }));
    const load = Promise.withResolvers<void>();
    await page.route('**/api/work-items/W-3/actions', async (route) => {
      await load.promise;
      await route.fallback();
    });
    await page.goto('/work-items/W-3');
    await expectPanel(page, /\w/);
    await expect(panel(page), 'what finished').toContainText('planning');
    await expect(panel(page)).toContainText(/load/i);
    await expect(panel(page)).not.toContainText(/\bclose\b/i, { useInnerText: true });
    await expect(giveReview(page)).toHaveCount(0);

    load.resolve();
    await expect(panel(page).getByRole('alert')).toContainText('It failed in Omnigrex.');
    await expect(panel(page)).not.toContainText(/\bclose\b/i, { useInnerText: true });
    await shows(page, idle({ actions: [implement, close] }));
    await panel(page).getByRole('button', { name: 'Try again' }).click();
    await expect(buttonOf(panel(page), 'implement')).toBeEnabled();
    await expect(panel(page).getByRole('alert')).toHaveCount(0);
  });
});

test('inadmissible-action-shows-reason beside a choice', async ({ page }) => {
  const reason = 'the plan has to be approved first.';
  await shows(page, idle({ actions: [replan, { ...implement, admissible: false, reason }, close] }));
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  await expect(buttonOf(panel(page), 'replan')).toBeEnabled();
  // The plan leaves open whether it stands with the choice or in the side column.
  const button = buttonOf(main(page), 'implement');
  await expect(button).toHaveCount(1);
  await expect(button).toBeDisabled();
  await expect(button).toHaveAccessibleDescription(
    /This is what implement does\..*the plan has to be approved first\./s,
  );
  await expect(page.getByText(reason)).toHaveCount(1);
});

test('the notes of a choice stay with their actions when somebody else chose first', async ({ page, events }) => {
  const [first, second] = [replan, declared('implement', { input: 'optional' })];
  await shows(page, idle({ actions: [first, second, close] }));
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  // Each has its own note.
  for (const [name, text] of [
    ['replan', 'Leave the licence out.'],
    ['implement', 'Mind the commas.'],
  ] as const) {
    // A button that opened its field may go or stay.
    const before = await panel(page).getByRole('textbox').count();
    const open = addNote(page);
    await open.nth(name === 'implement' && (await open.count()) === 2 ? 1 : 0).click();
    await expect(panel(page).getByRole('textbox')).toHaveCount(before + 1);
    await fieldOf(panel(page), name).fill(text);
  }

  // One is still possible, now from the side column, and one is not.
  await expect.poll(events.open).toBe(1);
  const hindered = { ...second, admissible: false, reason: 'a Stage runs.' };
  await shows(page, { ...running, list: { actions: [first, hindered, close] } });
  const writes = await answerWrites(page, accepted);
  await events.changed('W-3');
  await expect(page.getByRole('heading', { level: 1 })).toContainText('It goes on');
  await expectNoPanel(page);
  await expect(fieldOf(main(page), 'implement')).toHaveValue('Mind the commas.');
  await expect(buttonOf(main(page), 'implement')).toBeDisabled();
  await expect(main(page).getByText('a Stage runs.')).toBeVisible();
  await expectDraft(column(page), 'replan', 'Leave the licence out.');
  await sendOf(column(page), 'replan').click();
  await expect
    .poll(() => writes)
    .toEqual([
      { path: '/api/work-items/W-3/actions/replan', key: 'replan-1', body: { text: 'Leave the licence out.' } },
    ]);
});

test('a note stays when what a person can do cannot be read again, or the page itself', async ({ page, events }) => {
  await shows(page, idle({ actions: [replan, close] }));
  await page.goto('/work-items/W-3');
  await expectPanel(page, heading);
  await addNote(page).click();
  await fieldOf(panel(page), 'replan').fill('Leave the licence out.');
  await expect.poll(events.open).toBe(1);
  const again = [...planned, ...run('review', { from: 40, to: 50, outcome: 'refused', text: 'It is too short.' })];
  await shows(page, idle({ unreachable: 'It failed in Omnigrex.' }, again));
  await events.changed('W-3');
  await expect(panel(page)).toContainText('It is too short.');
  await expect(page.getByRole('alert').filter({ hasText: 'It failed in Omnigrex.' })).toBeVisible();
  await expect(fieldOf(main(page), 'replan')).toHaveValue('Leave the licence out.');

  await page.route('**/api/work-items/W-3', (route) =>
    route.fulfill({ status: 500, json: { error: 'The page failed, too.' } satisfies Schemas['Error'] }),
  );
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('The page failed, too.')).toBeVisible();
  await expect(fieldOf(main(page), 'replan')).toHaveValue('Leave the licence out.');
});
