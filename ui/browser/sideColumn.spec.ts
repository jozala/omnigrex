import type { Locator, Page } from '@playwright/test';
import {
  accepted,
  buttonOf,
  close,
  column,
  commit,
  declared,
  expectDraft,
  expectHindered,
  expectNoPanel,
  fieldOf,
  filledIn,
  handoff,
  main,
  noResume,
  proposal,
  resume,
  type Shown,
  sendOf,
  shows,
} from './acting';
import { answerWrites, expect, type Schemas } from './api';
import { contrasts } from './contrast';
import { test } from './events';
import { ann, attempt, expectFits, minute, placesOf, run, sizes, timelineOf, writer } from './reading';

// Slice D5 of the redesign, what a person can do on the page of a Work Item without having to (RD-14, UI-Q10, UI-Q12,
// UI-Q28; redesign plan section 3.3): the actions in the side column, the start of a Workflow, and the comment box.

const nothing = 'Nothing needs you now.';
const reason = 'the plan has to be approved first.';
const note = 'the Stage polishing starts once the Stage drafting has ended, unless the work ends first.';
const warning = 'the Stage translating used up its runs in this Attempt, so this moves the work to Human Handoff.';

const polish = declared('polish', { input: 'optional', note });
const translate = declared('translate', { input: 'required', warning });
const refresh = declared('refresh');
const publish = declared('publish', { input: 'optional', admissible: false, reason });

const works: Schemas['TimelineEntry'][] = [attempt(1, 0), ...run('drafting', { from: 0 })];
const list: Schemas['ActionList'] = {
  actions: [polish, translate, refresh, publish, noResume, close],
  review_commit: commit,
  review_starts: [{ verdict: 'changes_requested', stage: 'drafting' }],
};
const busy: Shown = { item: { state: 'running', active_stage: 'drafting' }, timeline: works, list };
const asked: Schemas['TimelineEntry'][] = [
  {
    kind: 'question_round',
    at: minute(5),
    author: writer,
    reference: 'R1',
    questions: [{ id: 'q', text: 'Which tone?' }],
  },
  {
    kind: 'answer',
    at: minute(9),
    author: ann,
    reference: 'A1',
    target: 'R1',
    answers: [{ question: 'q', text: 'A warm one.' }],
  },
];

const comment = (page: Page) => main(page).getByRole('textbox', { name: /comment/i });
const review = (within: Locator) => within.getByRole('button', { name: 'Give a Review' });

for (const [size, viewport] of sizes) {
  test.describe(`on a ${size}`, () => {
    test.use({ viewport });

    for (const [what, shown] of Object.entries<Shown>({
      'an agent works': busy,
      'a Stage waits for CI': {
        ...busy,
        item: { state: 'running', active_stage: 'drafting', stage_waits: { for: 'checks' }, change_proposal: proposal },
      },
      'an answered question waits for its agent': {
        ...busy,
        item: { state: 'waiting_for_input', active_stage: 'drafting' },
        timeline: [...works, ...asked],
      },
    })) {
      test(`actions-stay-closed-while-an-agent-works: while ${what}`, async ({ page }) => {
        await shows(page, shown);
        const writes = await answerWrites(page, accepted, accepted);
        await page.goto('/work-items/W-3');
        await expectNoPanel(page);
        await expect(page.getByText(nothing)).toHaveCount(1);
        for (const name of ['polish', 'translate', 'refresh', 'Close', 'Give a Review']) {
          await expect(buttonOf(column(page), name), `${name} in the side column`).toBeEnabled();
          await expect(buttonOf(main(page), name), `the buttons of ${name}`).toHaveCount(1);
        }
        // The only open field is that of the comment box.
        await expect(comment(page)).toBeVisible();
        await expect(main(page).getByRole('textbox')).toHaveCount(1);
        await expect(main(page).getByRole('radio')).toHaveCount(0);
        await expect(main(page).getByRole('combobox')).toHaveCount(0);
        expect(await filledIn(column(page)), 'the filled buttons of the side column').toEqual([]);

        // What a person should know before the click stands beside the button.
        for (const [name, says] of [
          ['polish', note],
          ['translate', warning],
        ] as const) {
          await expect(column(page).getByText(says)).toBeVisible();
          await expect(buttonOf(column(page), name)).toHaveAccessibleDescription(new RegExp(says));
        }
        await expectHindered(buttonOf(column(page), 'publish'), reason);

        // A click opens the field of an action that takes a text, and sends nothing.
        await buttonOf(column(page), 'polish').press('Enter');
        await expect(fieldOf(column(page), 'polish')).toBeFocused();
        await expect(main(page).getByRole('textbox')).toHaveCount(2);
        await page.keyboard.type('Mind the commas.');
        expect(writes, 'what the open field sent').toEqual([]);
        await expectFits(page);
        await sendOf(column(page), 'polish').click();
        const polished = {
          path: '/api/work-items/W-3/actions/polish',
          key: 'polish-1',
          body: { text: 'Mind the commas.' },
        };
        await expect.poll(() => writes).toEqual([polished]);
        // One that takes none is done at once.
        await buttonOf(column(page), 'refresh').click();
        await expect
          .poll(() => writes)
          .toEqual([polished, { path: '/api/work-items/W-3/actions/refresh', key: 'refresh-1', body: {} }]);
      });
    }

    test('the comment box stands below the timeline, with an instruction only while an agent takes one', async ({
      page,
      events,
    }) => {
      const refusal = 'no Stage is running on this Work Item right now.';
      const instruct = page.getByRole('button', { name: 'Send instruction' });
      await shows(page, busy);
      const writes = await answerWrites(page, accepted, accepted);
      await page.goto('/work-items/W-3');
      await expect(instruct).toBeEnabled();
      await expect(page.getByText(refusal)).toHaveCount(0);
      const [timeline] = await placesOf(timelineOf(page));
      const [field] = await placesOf(comment(page));
      expect(field?.top).toBeGreaterThanOrEqual(timeline?.bottom ?? Number.POSITIVE_INFINITY);
      await comment(page).fill('Keep it short.');

      // The agent ended its work while the person wrote.
      await expect.poll(events.open).toBe(1);
      await shows(page, {
        ...busy,
        item: { ...busy.item, active_stage: 'checks', stage_waits: { for: 'checks' } },
        more: { steering_refusal: refusal },
      });
      await events.changed('W-3');
      await expect(page.getByText(refusal)).toBeVisible();
      await expect(instruct).toHaveCount(0);
      await expect(comment(page)).toHaveValue('Keep it short.');
      expect((await filledIn(main(page))).length, 'the filled buttons of the one form').toBeLessThanOrEqual(1);
      await page.getByRole('button', { name: 'Send comment' }).click();
      await expect.poll(() => writes.length).toBe(1);
      await expect(comment(page)).toHaveValue('');

      await shows(page, busy);
      await events.changed('W-3');
      await expect(instruct).toBeEnabled();
      await comment(page).fill('Mind the commas.');
      await instruct.click();
      await expect
        .poll(() => writes.map(({ path, body }) => ({ path, body })))
        .toEqual([
          { path: '/api/work-items/W-3/comments', body: { text: 'Keep it short.' } },
          { path: '/api/work-items/W-3/steering', body: { text: 'Mind the commas.' } },
        ]);
    });
  });
}

test('actions-stay-closed-while-an-agent-works: closing asks first while an Attempt is active', async ({ page }) => {
  await shows(page, busy);
  const writes = await answerWrites(page, accepted);
  await page.goto('/work-items/W-3');
  await expectNoPanel(page);
  await buttonOf(column(page), 'Close').click();
  const dialog = page.getByRole('dialog', { name: /close/i });
  await expect(dialog).toContainText(/Attempt/);
  await expect(dialog.locator(':focus')).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(buttonOf(column(page), 'Close')).toBeFocused();
  expect(writes, 'what was sent before the person confirmed').toEqual([]);
  await buttonOf(column(page), 'Close').click();
  await dialog.getByRole('button', { name: /^close/i }).click();
  await expect.poll(() => writes).toEqual([{ path: '/api/work-items/W-3/close', key: 'close-1', body: null }]);
});

test('actions-stay-closed-while-an-agent-works: a field that a person opened stays, with what they wrote', async ({
  page,
  events,
}) => {
  await shows(page, busy);
  await page.goto('/work-items/W-3');
  await expectNoPanel(page);
  await buttonOf(column(page), 'translate').click();
  const field = fieldOf(column(page), 'translate');
  await field.fill('Into Polish.');
  await field.evaluate((element: HTMLTextAreaElement) => element.setSelectionRange(2, 5));
  await expect.poll(events.open).toBe(1);
  const later = { ...translate, key: 'translate-2' };
  await shows(page, {
    ...busy,
    item: { ...busy.item, title: 'Still at it' },
    timeline: [...works, { kind: 'refusal', at: minute(3), text: 'It was refused.' }],
    list: { ...list, actions: [polish, later, close] },
  });
  await events.changed('W-3');
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Still at it');
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Into Polish.');
  expect(
    await field.evaluate((element: HTMLTextAreaElement) => [element.selectionStart, element.selectionEnd]),
  ).toEqual([2, 5]);

  // Somebody closes the Work Item, so that the action is not offered any more.
  await shows(page, {
    item: { state: 'closed', title: 'Closed' },
    timeline: works,
    list: { actions: [{ kind: 'reopen', admissible: true, key: 'reopen-1' }] },
  });
  await events.changed('W-3');
  await expect(buttonOf(column(page), 'Reopen')).toBeVisible();
  await expect(fieldOf(main(page), 'translate')).toHaveValue('Into Polish.');
  await expect(
    main(page)
      .getByText(/not offered|not possible|no longer|any more/i)
      .first(),
  ).toBeVisible();
});

test('actions-stay-closed-while-an-agent-works: blanks are no text, and a refusal keeps what was written', async ({
  page,
}) => {
  await shows(page, busy);
  const writes = await answerWrites(page, { accepted: false, reason: 'Attempt 1 has ended.' }, accepted);
  await page.goto('/work-items/W-3');
  await expectNoPanel(page);
  await buttonOf(column(page), 'translate').click();
  await fieldOf(column(page), 'translate').fill('  ');
  await sendOf(column(page), 'translate').click({ force: true });
  await fieldOf(column(page), 'translate').fill('Into Polish.');
  await sendOf(column(page), 'translate').click();
  await expect(page.getByRole('alert')).toContainText('Attempt 1 has ended.');
  await expectDraft(column(page), 'translate', 'Into Polish.');
  await sendOf(column(page), 'translate').click();
  await expect.poll(() => writes.map(({ body }) => body)).toEqual(Array(2).fill({ text: 'Into Polish.' }));
});

for (const [state, shown] of Object.entries<Shown>({
  running: busy,
  human_handoff: {
    item: { state: 'human_handoff' },
    timeline: [attempt(1, 0), ...run('drafting', { from: 0, to: 9 }), handoff(9, 'The run of the agent failed.')],
    list: { actions: [refresh, publish, resume, close] },
  },
  completed: {
    item: { state: 'completed', change_proposal: proposal },
    timeline: [attempt(1, 0), ...run('drafting', { from: 0, to: 9, outcome: 'published', text: 'Wrote it.' })],
    more: { after_merge: 'closes' },
    list: { actions: [refresh, publish, resume, close] },
  },
  dormant: { item: { state: 'dormant' }, list: { actions: [refresh, publish, resume, close] } },
})) {
  test(`inadmissible-action-shows-reason in the side column: ${state}`, async ({ page }) => {
    await shows(page, shown);
    await page.goto('/work-items/W-3');
    await expectHindered(buttonOf(column(page), 'publish'), reason);
    await expect(column(page).getByText('This is what publish does.')).toBeVisible();
    await expect(buttonOf(main(page), 'publish')).toHaveCount(1);
    await expect(fieldOf(main(page), 'publish')).toHaveCount(0);
    // What the Workflow declares is no part of what a Human Handoff or a merge needs.
    await expect(buttonOf(column(page), 'refresh')).toBeEnabled();
  });
}

/** Where a person starts a Workflow, whose choice may be behind a button. */
async function start(within: Locator, workflow: string): Promise<void> {
  const [opener, choice] = [
    within.getByRole('button', { name: 'Start a Workflow' }),
    within.getByRole('combobox', { name: 'Workflow' }),
  ];
  await expect(opener.or(choice).first()).toBeVisible();
  if (!(await choice.isVisible())) {
    await opener.click();
  }
  await choice.selectOption(workflow);
  await within.getByRole('button', { name: 'Start', exact: true }).click();
}

test('"Start a Workflow" is there only when one can start, in the side column once one was started', async ({
  page,
}) => {
  const offered: Schemas['WorkflowStart'][] = [
    { name: 'delivery', admissible: true, key: 'start-1' },
    { name: 'audit', admissible: false, reason: 'nobody may start it.', key: 'start-2' },
  ];
  const active = offered.map((one) => ({ ...one, admissible: false, reason: 'Attempt 1 is active.' }));
  await shows(page, { ...busy, starts: active });
  await page.goto('/work-items/W-3');
  await expectNoPanel(page);
  await expect(page.getByText(/start a workflow/i)).toHaveCount(0);
  await expect(main(page).getByRole('combobox')).toHaveCount(0);

  const never = { workflow: undefined, started_at: undefined };
  for (const { item, timeline, where } of [
    { item: { state: 'completed' }, timeline: works, where: column },
    { item: { state: 'dormant' }, timeline: works, where: column },
    // Before the first start, that is what a person comes for, so it may stand in the main part.
    { item: { state: 'not_started', ...never }, timeline: [], where: main },
  ] as (Pick<Shown, 'item' | 'timeline'> & { where: (page: Page) => Locator })[]) {
    await shows(page, { item, timeline, starts: offered });
    const writes = await answerWrites(page, accepted);
    await page.goto('/work-items/W-3');
    await expect(buttonOf(column(page), 'Close')).toBeVisible();
    expect(writes).toEqual([]);
    await start(where(page), 'delivery');
    await expect(main(page).getByRole('combobox', { name: 'Workflow' })).toHaveCount(1);
    await expect
      .poll(() => writes)
      .toEqual([{ path: '/api/work-items/W-3/start', key: 'start-1', body: { workflow: 'delivery' } }]);
  }
});

test('who started a Workflow first is told, though none can start any more', async ({ page }) => {
  const item = { state: 'completed' } as const;
  await shows(page, { item, timeline: works, starts: [{ name: 'delivery', admissible: true, key: 'start-1' }] });
  const carl: Schemas['ActionResult'] = {
    accepted: true,
    by: { kind: 'user', name: 'Carl Berg' },
    repeated: 'by_somebody_else',
  };
  await answerWrites(page, carl);
  await page.goto('/work-items/W-3');
  await expect(buttonOf(column(page), 'Close')).toBeVisible();
  const starts = [{ name: 'delivery', admissible: false, reason: 'Attempt 2 is active.', key: 'start-2' }];
  await page.route('**/api/work-items/W-3/start', async (route) => {
    await shows(page, { ...busy, starts });
    // The answer above decides it.
    await route.fallback();
  });
  await start(column(page), 'delivery');
  await expect(page.getByText(nothing)).toHaveCount(1);
  await expect(page.getByRole('status').filter({ hasText: 'Carl Berg' })).toBeVisible();
  await expect(main(page).getByRole('combobox', { name: 'Workflow' })).toHaveCount(0);
  await expect(main(page).getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`the actions of the side column can be read and hit with a finger, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    // A disabled button needs no contrast.
    await shows(page, { ...busy, list: { ...list, actions: [polish, translate, refresh, close] } });
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      await page.goto('/work-items/W-3');
      await expectNoPanel(page);
      await buttonOf(column(page), 'polish').click();
      await fieldOf(column(page), 'polish').fill('Mind the commas.');
      const { texts } = await contrasts(page, 'main, main *');
      const measured = texts.map(({ text }) => text).join(' ');
      for (const text of [note, warning, 'refresh', 'Give a Review']) {
        expect(measured).toContain(text);
      }
      expect(
        texts.filter(({ contrast }) => contrast < 4.5),
        `the texts with too little contrast on a ${size}`,
      ).toEqual([]);
      if (size === 'phone') {
        const controls = [...(await column(page).getByRole('button').all()), fieldOf(column(page), 'polish')];
        expect(controls.length).toBeGreaterThan(4);
        for (const control of controls) {
          const { height } = (await control.boundingBox()) ?? { height: 0 };
          expect(Math.round(height), `the height of ${control}`).toBeGreaterThanOrEqual(44);
        }
      }
      await expect(review(column(page))).toBeVisible();
    }
  });
}
