import type { Page } from '@playwright/test';
import {
  accepted,
  buttonOf,
  close,
  column,
  commit,
  declared,
  expectHindered,
  expectNoPanel,
  expectPanel,
  filledIn,
  handoff,
  main,
  noResume,
  panel,
  proposal,
  reopen,
  resume,
  type Shown,
  shows,
} from './acting';
import { answerWrites, decides, expect, type Schemas } from './api';
import { test } from './events';
import { openReview, openText } from './forms';
import { attempt, minute, run, words, writer } from './reading';

// What the acceptance tests of slice D5 of the redesign leave open: what a person can do while the page does not know it
// yet or not any more, and what becomes of a dialog, a draft, and an outcome when the Work Item changes meanwhile.

const newer = 'f'.repeat(40);
const failing = 'It failed in Omnigrex.';
const outage = 'the Code Host cannot be reached now, so nobody can tell which commit a Review judges.';
const starts: Schemas['ReviewStart'][] = [{ verdict: 'changes_requested', stage: 'respond' }];
const drafted = [attempt(1, 0), ...run('drafting', { from: 0, to: 9, outcome: 'planned', text: 'It is planned.' })];

const idle = (list: Schemas['ActionList'], more: Partial<Shown> = {}): Shown => ({
  item: { state: 'idle', change_proposal: proposal },
  timeline: drafted,
  list,
  ...more,
});
const running = (list: Schemas['ActionList'], stage = 'drafting'): Shown => ({
  item: { state: 'running', active_stage: stage, title: `It runs ${stage}`, change_proposal: proposal },
  timeline: [...drafted, ...run(stage, { from: 10 })],
  list,
});
const completed = (list: Shown['list'] = { actions: [resume, close], review_commit: commit, review_starts: starts }) =>
  ({
    item: { state: 'completed', change_proposal: proposal },
    timeline: [...drafted, { kind: 'attempt_completed', at: minute(9), attempt: 1 }],
    more: { after_merge: 'closes' },
    list,
  }) satisfies Shown;
const closed: Shown = {
  item: { state: 'closed', title: 'It is closed', change_proposal: proposal },
  timeline: drafted,
  list: { actions: [reopen] },
};

const dialog = (page: Page) => page.getByRole('dialog');
const heading = (page: Page) => page.locator('h1');
const body = (page: Page) => page.evaluate(() => document.activeElement === document.body);

/** Shows W-3 from now on, but holds back every read of path until it is let go, and tells an open page of it. */
async function showsLate(page: Page, shown: Shown, path: 'actions' | 'workflows', tell?: (id: string) => void) {
  await shows(page, shown);
  const { promise, resolve } = Promise.withResolvers<void>();
  await page.route(`**/api/work-items/W-3/${path}`, async (route) => {
    await promise;
    await route.fallback();
  });
  tell?.('W-3');
  return resolve;
}

test.describe('until the page read what a person can do after the Work Item changed', () => {
  const early = 'a Stage runs.';
  const implement = declared('implement', { key: 'implement-2' });
  const replan = (key: string) => declared('replan', { input: 'optional', key, note: `This is the note of ${key}.` });

  for (const { title, action } of [
    { title: 'Choose how to go on', action: implement },
    {
      title: 'No action is possible now',
      action: { ...implement, admissible: false, reason: 'the plan has to be approved first.' },
    },
  ]) {
    test(`the panel says and offers nothing of before: ${title}`, async ({ page, events }) => {
      const before = [{ ...implement, admissible: false, reason: early }, declared('polish'), close];
      await shows(page, running({ actions: before }));
      await page.goto('/work-items/W-3');
      await expect(column(page).getByText(early)).toBeVisible();
      await expect.poll(events.open).toBe(1);
      const letGo = await showsLate(page, idle({ actions: [action, close] }), 'actions', events.changed);
      await expectPanel(page, 'What can be done next is not known');
      await expect(panel(page)).toContainText('Loading what you can do');
      await expect(main(page)).not.toContainText(early);
      await expect(main(page).getByRole('button', { name: /implement|polish/ })).toHaveCount(0);
      letGo();
      await expectPanel(page, title);
      await expect(panel(page)).not.toContainText('Loading');
      await expect(buttonOf(panel(page), 'implement')).toBeVisible();
    });
  }

  test('a field that a person opened stays, and sends nothing before', async ({ page, events }) => {
    await shows(page, idle({ actions: [replan('replan-1'), implement, close] }));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    const field = await openText(page, 'replan');
    const again = [...drafted, ...run('review', { from: 10, to: 12, outcome: 'refused', text: 'It is too short.' })];
    const later = idle({ actions: [replan('replan-2'), implement, close] }, { timeline: again });
    const letGo = await showsLate(page, later, 'actions', events.changed);
    await expect(panel(page)).toContainText('It is too short.');
    await expect(field, 'though nothing is in it').toBeFocused();
    await expect(page.getByText('Loading what you can do')).toHaveCount(1);
    await page.keyboard.type('Leave the licence out.');
    await expect(panel(page)).not.toContainText('This is the note');
    await expect(buttonOf(panel(page), 'implement')).toHaveCount(0);
    const writes = await answerWrites(page, accepted);
    await expect(buttonOf(panel(page), 'replan')).toBeDisabled();
    await buttonOf(panel(page), 'replan').click({ force: true });
    letGo();
    await expect(buttonOf(panel(page), 'replan')).toBeEnabled();
    await expect(panel(page)).toContainText('This is the note of replan-2.');
    await expect(field).toHaveValue('Leave the licence out.');
    expect(writes).toEqual([]);
    await buttonOf(panel(page), 'replan').click();
    const sent = { key: 'replan-2', body: { text: 'Leave the licence out.' } };
    await expect.poll(() => writes).toEqual([{ path: '/api/work-items/W-3/actions/replan', ...sent }]);
  });

  test('a button of the side column keeps its place and the focus, and sends nothing', async ({ page, events }) => {
    const polish = (key: string) => declared('polish', { key });
    await shows(page, running({ actions: [polish('polish-1'), noResume, close] }));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    const writes = await answerWrites(page, accepted);
    const button = buttonOf(column(page), 'polish');
    await button.focus();
    const later = running({ actions: [polish('polish-2'), noResume, close] }, 'checking');
    const letGo = await showsLate(page, later, 'actions', events.changed);
    await expect(button).toBeDisabled();
    await expect(button).toBeFocused();
    await page.keyboard.press('Enter');
    await expect(column(page)).toContainText('Loading what you can do');
    // An impossible resume says nothing that helps while the work goes on.
    await expect(buttonOf(main(page), 'Resume')).toHaveCount(0);
    letGo();
    await expect(button).toBeEnabled();
    await expect(button).toBeFocused();
    await expect(buttonOf(main(page), 'Resume')).toHaveCount(0);
    expect(writes).toEqual([]);
    await page.keyboard.press('Enter');
    await expect.poll(() => writes.map(({ key }) => key)).toEqual(['polish-2']);
  });

  test('the question whether to close stays, and closes nothing', async ({ page, events }) => {
    await shows(page, running({ actions: [noResume, close] }));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await buttonOf(column(page), 'Close').click();
    const confirm = dialog(page).getByRole('button', { name: 'Close Work Item' });
    const writes = await answerWrites(page, accepted);
    const later = running({ actions: [noResume, { ...close, key: 'close-2' }] }, 'checking');
    const letGo = await showsLate(page, later, 'actions', events.changed);
    await expect(confirm).toBeDisabled();
    await confirm.click({ force: true });
    letGo();
    await expect(confirm).toBeEnabled();
    expect(writes).toEqual([]);
    await confirm.click();
    await expect.poll(() => writes.map(({ key }) => key)).toEqual(['close-2']);
  });

  test('no Workflow starts', async ({ page, events }) => {
    const offered = (key: string) => [{ name: 'delivery', admissible: true, key }];
    await shows(page, { ...completed(), starts: offered('start-1') });
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
    const said: Schemas['TimelineEntry'] = { kind: 'review', at: minute(20), author: writer, text: 'It reads well.' };
    const later = { ...completed(), timeline: [...completed().timeline, said], starts: offered('start-2') };
    const letGo = await showsLate(page, later, 'workflows', events.changed);
    const writes = await answerWrites(page, accepted);
    const start = page.getByRole('button', { name: 'Start', exact: true });
    await expect(start).toBeDisabled();
    await start.click({ force: true });
    letGo();
    await expect(start).toBeEnabled();
    expect(writes).toEqual([]);
    await start.click();
    await expect.poll(() => writes.map(({ key }) => key)).toEqual(['start-2']);
  });
});

for (const { what, shown, place, name } of [
  { what: 'while an agent works', shown: running, place: column, name: 'Close' },
  { what: 'when a person merges', shown: completed, place: column, name: 'Close' },
  {
    what: 'in a Human Handoff',
    shown: (list: Schemas['ActionList']): Shown => ({
      item: { state: 'human_handoff' },
      timeline: [...drafted, handoff(10, 'The agent is blocked and needs a person.')],
      list,
    }),
    place: panel,
    name: 'Resume',
  },
]) {
  test(`the actions load, and can be read again after they failed: ${what}`, async ({ page }) => {
    const list = { actions: [resume, close] };
    const letGo = await showsLate(page, { ...shown(list), list: { unreachable: failing } }, 'actions');
    await page.goto('/work-items/W-3');
    await expect(place(page)).toContainText('Loading what you can do');
    await expect(page.getByText('Loading what you can do')).toHaveCount(1);
    letGo();
    await expect(page.getByRole('alert')).toHaveCount(1);
    await expect(place(page).getByRole('alert')).toContainText(failing);
    await expect(main(page)).not.toContainText('Loading what you can do');
    await shows(page, shown(list));
    await place(page).getByRole('button', { name: 'Try again' }).click();
    await expect(buttonOf(place(page), name)).toBeEnabled();
    await expect(page.getByRole('alert')).toHaveCount(0);
  });
}

test.describe('what nobody can tell about a Review is not said to be nothing', () => {
  const reason = 'the plan has to be approved first.';
  for (const { what, actions, title } of [
    { what: 'without a declared action', actions: [close], title: 'What can be done next is not known' },
    {
      what: 'beside an impossible action',
      actions: [declared('implement', { admissible: false, reason }), close],
      title: 'No action is possible now',
    },
  ]) {
    test(what, async ({ page }) => {
      await shows(page, idle({ actions, review_unavailable: outage }));
      await page.goto('/work-items/W-3');
      await expectPanel(page, title);
      await expect(page.getByText(outage), 'the reason stands once').toHaveCount(1);
      await expectHindered(buttonOf(panel(page), 'Give a Review'), outage);
      await expect(panel(page)).not.toContainText(/\bclose\b|start nothing|can still move/i, { useInnerText: true });
    });
  }

  test('also when the actions of the Workflow are not known either', async ({ page }) => {
    const unavailable = 'the Code Host cannot be reached now, so the actions of the Workflow are missing here.';
    await shows(page, idle({ actions: [close], unavailable, review_unavailable: outage }));
    await page.goto('/work-items/W-3');
    await expectPanel(page, 'What can be done next is not known');
    await expect(panel(page)).toContainText(unavailable);
    await expect(panel(page)).not.toContainText(/\bclose\b|start nothing|can still move/i, { useInnerText: true });
    await expectHindered(buttonOf(column(page), 'Give a Review'), outage);
  });
});

test('a confirmation of closing is over with the work, and does not come back with it', async ({ page, events }) => {
  const list = { actions: [resume, close], review_commit: commit, review_starts: starts };
  await shows(page, running(list));
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  await buttonOf(column(page), 'Close').click();
  await expect(dialog(page)).toBeVisible();
  await shows(page, completed());
  events.changed('W-3');
  await expect(heading(page)).toContainText('Add a farewell');
  await expect(dialog(page)).toHaveCount(0);
  await expect(buttonOf(column(page), 'Close')).toBeFocused();

  const review = await openReview(page);
  await shows(page, running(list, 'responding'));
  events.changed('W-3');
  await expect(heading(page)).toContainText('It runs responding');
  await expect(buttonOf(column(page), 'Close')).toBeEnabled();
  await expect(dialog(page)).toHaveCount(1);
  await expect(review).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog(page)).toHaveCount(0);
  const writes = await answerWrites(page, accepted);
  await buttonOf(column(page), 'Close').click();
  await dialog(page).getByRole('button', { name: 'Close Work Item' }).click();
  await expect.poll(() => writes.map(({ path }) => path)).toEqual(['/api/work-items/W-3/close']);
});

test('a dialog whose opener is gone leaves the focus with what a person can do', async ({ page, events }) => {
  await shows(page, completed());
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  await buttonOf(panel(page), 'Ask for changes').click();
  await expect(dialog(page).getByRole('radio', { name: 'Request changes' })).toBeFocused();
  const list = { actions: [close], review_commit: commit, review_starts: starts };
  await shows(page, running(list));
  events.changed('W-3');
  await expect(heading(page)).toContainText('It runs');
  await page.keyboard.press('Escape');
  await expect(page.locator('#actions')).toBeFocused();
  await expectNoPanel(page);

  // After the merge the panel has the button, and the confirmation goes with the one before.
  await shows(page, idle({ actions: [close] }));
  await page.reload();
  await expect.poll(events.open).toBe(1);
  await buttonOf(column(page), 'Close').click();
  await expect(dialog(page)).toBeVisible();
  await shows(page, idle({ actions: [close] }, { item: { state: 'idle', merged: true, change_proposal: proposal } }));
  events.changed('W-3');
  await expectPanel(page, 'Close the Work Item');
  await expect(dialog(page)).toHaveCount(0);
  await expect(panel(page)).toBeFocused();
});

test.describe('the verdict that the page chose is no draft', () => {
  const ask = async (page: Page) => {
    await shows(page, completed());
    await page.goto('/work-items/W-3');
    await buttonOf(panel(page), 'Ask for changes').click();
    await expect(dialog(page).getByRole('radio', { name: 'Request changes' })).toBeChecked();
    await dialog(page).getByRole('button', { name: 'Back' }).click();
    await expect(dialog(page)).toHaveCount(0);
  };

  test('so a closed Work Item offers no Review', async ({ page, events }) => {
    await ask(page);
    await expect.poll(events.open).toBe(1);
    await shows(page, closed);
    events.changed('W-3');
    await expect(buttonOf(column(page), 'Reopen')).toBeEnabled();
    await expect(buttonOf(main(page), 'Give a Review')).toHaveCount(0);
  });

  test('so the Review is of the commit that the page has now', async ({ page, events }) => {
    await ask(page);
    await expect.poll(events.open).toBe(1);
    const list = { actions: [close], review_commit: newer, review_starts: starts };
    await shows(page, { ...completed(list), timeline: [...completed().timeline, ...run('checks', { from: 20 })] });
    events.changed('W-3');
    await expect(main(page)).toContainText('checks');
    await expect(buttonOf(column(page), 'Resume')).toHaveCount(0);
    const review = await openReview(page);
    await expect(review).toContainText(newer.slice(0, 12));
    await expect(review).not.toContainText(commit.slice(0, 12));
    // It can also be sent as it is.
    const writes = await answerWrites(page, accepted);
    await review.getByRole('button', { name: 'Submit the Review' }).click();
    const sent = { verdict: 'changes_requested', text: '', commit: newer, comments: [] };
    await expect.poll(() => writes.map(({ body }) => body)).toEqual([sent]);
  });
});

test('a Review that a person writes on after a new commit stays one of the commit that they saw', async ({
  page,
  events,
}) => {
  await shows(page, completed());
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  await buttonOf(panel(page), 'Ask for changes').click();
  const text = dialog(page).getByRole('textbox', { name: 'Text' });
  await text.fill('Greet them ');
  await shows(page, running({ actions: [close], review_commit: newer, review_starts: starts }));
  events.changed('W-3');
  await expect(dialog(page)).toContainText(newer.slice(0, 12));
  await text.pressSequentially('by name.');
  const writes = await answerWrites(page, accepted);
  await dialog(page).getByRole('button', { name: 'Submit the Review' }).click();
  await expect.poll(() => writes.map(({ body }) => body)).toMatchObject([{ commit, text: 'Greet them by name.' }]);
});

test('a file of spaces is none, also after the dialog was closed', async ({ page }) => {
  await shows(page, completed());
  await page.goto('/work-items/W-3');
  await buttonOf(panel(page), 'Ask for changes').click();
  await dialog(page).getByRole('button', { name: 'Add a comment on a line' }).click();
  await dialog(page).getByRole('textbox', { name: 'File' }).fill('  ');
  await dialog(page).getByRole('spinbutton', { name: 'Line' }).fill('12');
  await dialog(page).getByRole('textbox', { name: 'Comment' }).fill('Say this in one sentence.');
  await page.keyboard.press('Escape');
  const review = await openReview(page);
  const writes = await answerWrites(page, accepted);
  await review.getByRole('button', { name: 'Submit the Review' }).click();
  await expect(review.getByRole('textbox', { name: 'File' })).toBeFocused();
  expect(writes).toEqual([]);
  await review.getByRole('textbox', { name: 'File' }).fill('docs/greeting.md');
  await review.getByRole('button', { name: 'Submit the Review' }).click();
  await expect.poll(() => writes.length).toBe(1);
});

test('who asks for changes that start at once sees what became of it, though the panel goes', async ({ page }) => {
  await shows(page, completed());
  await decides(page, 'W-3/reviews', async () => {
    await shows(page, running({ actions: [close], review_commit: commit, review_starts: starts }, 'respond'));
    return accepted;
  });
  await page.goto('/work-items/W-3');
  await buttonOf(panel(page), 'Ask for changes').click();
  await dialog(page).getByRole('textbox', { name: 'Text' }).fill('Greet them by name.');
  await dialog(page).getByRole('button', { name: 'Submit the Review' }).click();
  await expect(heading(page)).toContainText('It runs respond');
  await expectNoPanel(page);
  await expect(dialog(page)).toHaveCount(0);
  const done = main(page).getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' });
  await expect(done).toBeInViewport();
  await expect(column(page).getByText('Done, by Ann Nowak.')).toHaveCount(0);
  expect(await body(page), 'the focus is on nothing').toBe(false);
});

test('"Ask for changes" waits for the actions', async ({ page }) => {
  const letGo = await showsLate(page, completed(), 'actions');
  await page.goto('/work-items/W-3');
  await expectHindered(buttonOf(panel(page), 'Ask for changes'), 'What you can do is still loading.');
  letGo();
  await expect(buttonOf(panel(page), 'Ask for changes')).toBeEnabled();
  await expect(main(page)).not.toContainText('still loading');
});

test('what became of an action stands where the person did it, whatever they click meanwhile', async ({ page }) => {
  const publish = declared('publish', { admissible: false, reason: 'it is early.' });
  await shows(page, idle({ actions: [declared('implement'), declared('replan'), publish, resume, close] }));
  const { promise, resolve } = Promise.withResolvers<void>();
  await decides(page, 'W-3/actions/implement', async () => {
    await promise;
    return { accepted: false, reason: 'Attempt 2 is active.' };
  });
  await decides(page, 'W-3/close', () => ({ accepted: false, reason: 'It is closed already.' }));
  await page.goto('/work-items/W-3');
  // Several buttons of the same kind, of which the page prefers none.
  await expectPanel(page, 'Choose how to go on');
  expect(await filledIn(panel(page))).toEqual([]);
  await buttonOf(panel(page), 'implement').click();
  await expect(main(page).getByText('Sending…')).toBeVisible();
  const confirm = async () => {
    await buttonOf(column(page), 'Close').click();
    await dialog(page).getByRole('button', { name: 'Close Work Item' }).click();
  };
  await confirm();
  await expect(main(page).getByText('Sending…')).toBeVisible();
  await expect(column(page).getByText('Sending…')).toHaveCount(0);
  resolve();
  await expect(main(page).getByRole('alert')).toHaveText('Attempt 2 is active.');
  await expect(column(page).getByRole('alert')).toHaveCount(0);
  await confirm();
  await expect(column(page).getByRole('alert')).toHaveText('It is closed already.');
  await expect(main(page).getByRole('alert')).toHaveCount(1);
});

for (const { what, answer, says } of [
  { what: 'cannot be read', answer: { status: 500, json: { error: failing } }, says: failing },
  { what: 'are invalid', answer: { json: { workflows: [], unreadable: 'no stages.' } }, says: 'no stages.' },
] as const) {
  test(`Workflows that ${what} are told only where one can start`, async ({ page }) => {
    for (const { shown, can } of [
      { shown: running({ actions: [close] }), can: false },
      { shown: idle({ actions: [close] }), can: false },
      { shown: { ...completed(), item: { ...completed().item, merged: true } }, can: false },
      { shown: completed(), can: true },
      { shown: { ...completed(), item: { state: 'dormant' } } satisfies Shown, can: true },
    ]) {
      await shows(page, shown);
      const { promise, resolve } = Promise.withResolvers<void>();
      await page.route('**/api/work-items/W-3/workflows', async (route) => {
        await route.fulfill(answer);
        resolve();
      });
      await page.goto('/work-items/W-3');
      await expect(buttonOf(main(page), 'Close')).toBeEnabled();
      await promise;
      const section = column(page).getByRole('region', { name: 'Start a Workflow' });
      if (can) {
        await expect(section).toContainText(says);
      } else {
        await page.waitForTimeout(200);
        await expect(section).toHaveCount(0);
        await expect(page.getByText(says)).toHaveCount(0);
      }
    }
    if (what === 'cannot be read') {
      await shows(page, { ...completed(), starts: [{ name: 'delivery', admissible: true, key: 'start-1' }] });
      await column(page).getByRole('button', { name: 'Try again' }).click();
      await expect(page.getByRole('combobox', { name: 'Workflow' })).toBeEnabled();
    }
  });
}

test('the panel shows a report whole of which the Human Handoff has only the beginning', async ({ page }) => {
  const report = `${words('report', 700)} the-end-of-it`;
  const cut = `Stage drafting declared blocked: ${report.slice(0, 4000)}...`;
  await shows(page, {
    item: { state: 'human_handoff' },
    timeline: [
      attempt(1, 0),
      ...run('drafting', { from: 0, to: 9, outcome: 'blocked', text: report }),
      handoff(9, 'The agent is blocked and needs a person.', cut),
    ],
    list: { actions: [resume, close] },
  });
  await page.goto('/work-items/W-3');
  await expectPanel(page, 'Resume the work');
  await expect(panel(page)).toContainText('the-end-of-it');
  await expect(panel(page)).not.toContainText('declared blocked');
});

const asked = (reference: string, open?: boolean): Schemas['TimelineEntry'] => ({
  kind: 'question_round',
  at: minute(Number(reference.slice(1))),
  author: writer,
  reference,
  open,
  questions: [{ id: 'q', text: `Which file has ${reference}?` }],
});

test('nothing asks for anything after the merge where the work ended or an agent still runs', async ({ page }) => {
  for (const state of ['completed', 'running', 'dormant'] as const) {
    await shows(page, {
      item: { state, title: state, merged: true, change_proposal: proposal },
      timeline: [...drafted, asked('R1', state === 'running')],
      more: { after_merge: 'stays_open' },
    });
    await page.goto('/work-items/W-3');
    await expect(heading(page)).toContainText(state);
    await expect(buttonOf(column(page), 'Close')).toBeEnabled();
    await expectNoPanel(page);
  }
});

for (const state of ['idle', 'waiting_for_input'] as const) {
  test(`closing after the merge asks first while the Attempt is active: ${state}`, async ({ page }) => {
    await shows(page, { item: { state, merged: true, change_proposal: proposal }, timeline: drafted });
    const writes = await answerWrites(page, accepted);
    await page.goto('/work-items/W-3');
    await expectPanel(page, 'Close the Work Item');
    await buttonOf(panel(page), 'Close').click();
    await expect(dialog(page)).toContainText('Closing cancels the active Attempt');
    await dialog(page).getByRole('button', { name: 'Keep open' }).click();
    await expect(buttonOf(panel(page), 'Close')).toBeFocused();
    expect(writes).toEqual([]);
    await buttonOf(panel(page), 'Close').click();
    await dialog(page).getByRole('button', { name: 'Close Work Item' }).click();
    await expect.poll(() => writes.map(({ path }) => path)).toEqual(['/api/work-items/W-3/close']);
  });
}

test('the same words for two rounds are two answers, also when nobody knows of the first', async ({ page, events }) => {
  const waits = (...rounds: Schemas['TimelineEntry'][]): Shown => ({
    item: { state: 'waiting_for_input', active_stage: 'drafting' },
    timeline: [attempt(1, 0), ...rounds],
  });
  await shows(page, waits(asked('R1', true)));
  const writes = await decides(page, 'W-3/answers', (write) => (write === 1 ? 'lost' : accepted));
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  const send = async (reference: string) => {
    await panel(page).getByRole('group', { name: reference }).getByRole('textbox').fill('farewell.txt');
    await buttonOf(panel(page), 'Send answers').click();
  };
  await send('R1');
  await expect(main(page).getByRole('alert')).toBeVisible();
  await shows(page, waits(asked('R1'), asked('R2', true)));
  events.changed('W-3');
  await send('R2');
  await expect.poll(() => writes.map(({ body }) => body)).toMatchObject([{ target: 'R1' }, { target: 'R2' }]);
  expect(writes[0]?.key).toMatch(/\S/);
  expect(writes[1]?.key).not.toBe(writes[0]?.key);
});
