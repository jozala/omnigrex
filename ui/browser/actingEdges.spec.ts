import type { Locator, Page } from '@playwright/test';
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

/** Submits the form of button in a way that a disabled button does not stop. */
const submitAnyway = (button: Locator) =>
  button.evaluate((element: HTMLButtonElement) => element.form?.requestSubmit());

/** Shows W-3 from now on, but holds back every read of path until it is let go, and tells an open page of it. */
async function showsLate(
  page: Page,
  shown: Shown,
  path: 'actions' | 'workflows',
  tell?: (id: string) => Promise<void>,
) {
  await shows(page, shown);
  const { promise, resolve } = Promise.withResolvers<void>();
  await page.route(`**/api/work-items/W-3/${path}`, async (route) => {
    await promise;
    await route.fallback();
  });
  await tell?.('W-3');
  return resolve;
}

test.describe('until the page read what a person can do after the Work Item changed', () => {
  const early = 'a Stage runs.';
  const implement = declared('implement', { key: 'implement-2' });
  const replan = (key: string) => declared('replan', { input: 'optional', key, note: `This is the note of ${key}.` });

  for (const { title, action, before, meanwhile } of [
    {
      title: 'Choose how to go on',
      action: implement,
      before: declared('polish'),
      meanwhile: 'Choose how to go on',
    },
    {
      title: 'No action is possible now',
      action: { ...implement, admissible: false, reason: 'the plan has to be approved first.' },
      before: declared('polish', { admissible: false, reason: early }),
      meanwhile: 'What can be done next is not known',
    },
  ]) {
    test(`the panel says and offers nothing of before: ${title}`, async ({ page, events }) => {
      await shows(page, running({ actions: [{ ...implement, admissible: false, reason: early }, before, close] }));
      await page.goto('/work-items/W-3');
      await expect(column(page).getByText(early).first()).toBeVisible();
      await expect.poll(events.open).toBe(1);
      const letGo = await showsLate(page, idle({ actions: [action, close] }), 'actions', events.changed);
      await expectPanel(page, meanwhile);
      await expect(panel(page)).toContainText('Loading…');
      await expect(main(page)).not.toContainText(early, { useInnerText: true });
      for (const name of ['implement', 'polish']) {
        await expect(buttonOf(main(page), name)).toBeDisabled();
        await expect(buttonOf(main(page), name)).not.toHaveAccessibleDescription(/a Stage runs/i);
      }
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
    await expect(page.getByText('Loading…')).toHaveCount(1);
    await page.keyboard.type('Leave the licence out.');
    await expect(panel(page)).not.toContainText('This is the note', { useInnerText: true });
    await expect(buttonOf(panel(page), 'implement')).toBeDisabled();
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
    const redraft = declared('redraft', { admissible: false, merged: true, reason: 'it was merged.' });
    await shows(page, running({ actions: [polish('polish-1'), redraft, noResume, close] }));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    const writes = await answerWrites(page, accepted);
    const button = buttonOf(column(page), 'polish');
    await expect(buttonOf(column(page), 'redraft')).toHaveAccessibleDescription(/was merged/);
    await button.focus();
    const later = running({ actions: [polish('polish-2'), redraft, noResume, close] }, 'checking');
    const letGo = await showsLate(page, later, 'actions', events.changed);
    await expect(button).toBeDisabled();
    await expect(button).toBeFocused();
    await page.keyboard.press('Enter');
    await submitAnyway(button);
    await expect(column(page)).toContainText('Loading…');
    await expect(buttonOf(column(page), 'redraft')).not.toHaveAccessibleDescription(/was merged/);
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

  const said = (from: number): Schemas['TimelineEntry'] => ({
    kind: 'review',
    at: minute(from),
    author: writer,
    text: 'It reads well.',
  });
  const merged = (list: Schemas['ActionList'], ...more: Schemas['TimelineEntry'][]) =>
    idle(list, {
      item: { state: 'idle', merged: true, change_proposal: proposal },
      timeline: [...drafted, ...more],
    });
  const handedOver = (list: Schemas['ActionList'], ...more: Schemas['TimelineEntry'][]): Shown => ({
    item: { state: 'human_handoff' },
    timeline: [...drafted, handoff(10, 'The agent is blocked and needs a person.'), ...more],
    list,
  });

  for (const { name, shown } of [
    {
      name: 'implement',
      shown: (key: string, ...more: Schemas['TimelineEntry'][]) => {
        const actions = [declared('implement', { key, note: 'It waits for CI.' }), declared('polish'), close];
        return idle({ actions }, { timeline: [...drafted, ...more] });
      },
    },
    {
      name: 'Resume',
      shown: (key: string, ...more: Schemas['TimelineEntry'][]) =>
        handedOver({ actions: [{ ...resume, key }, close] }, ...more),
    },
    {
      name: 'Close',
      shown: (key: string, ...more: Schemas['TimelineEntry'][]) => merged({ actions: [{ ...close, key }] }, ...more),
    },
  ]) {
    test(`a button of the panel keeps its place and the focus, and sends nothing: ${name}`, async ({
      page,
      events,
    }) => {
      await shows(page, shown('early'));
      await page.goto('/work-items/W-3');
      await expect.poll(events.open).toBe(1);
      const writes = await answerWrites(page, accepted);
      const button = buttonOf(panel(page), name);
      await expect(button).toBeEnabled();
      await button.focus();
      const title = await panel(page).getByRole('heading', { level: 2 }).first().innerText();
      const before = await panel(page).boundingBox();
      const place = await button.boundingBox();
      const letGo = await showsLate(page, shown('late', said(20)), 'actions', events.changed);
      await expect(panel(page)).toContainText('Loading…');
      await expect(button).toBeDisabled();
      await expect(button).toBeFocused();
      // It is no news, and moves nothing.
      await expect(main(page).getByRole('status')).toHaveCount(0);
      await expectPanel(page, title);
      expect(await panel(page).boundingBox()).toEqual(before);
      expect(await button.boundingBox()).toEqual(place);
      await expect(panel(page)).not.toContainText('It waits for CI', { useInnerText: true });
      await page.keyboard.press('Enter');
      await expect(dialog(page)).toHaveCount(0);
      letGo();
      await expect(button).toBeEnabled();
      await expect(button).toBeFocused();
      await expect(panel(page)).not.toContainText('Loading');
      expect(writes).toEqual([]);
      await page.keyboard.press('Enter');
      if (name === 'Close') {
        await dialog(page).getByRole('button', { name: 'Close Work Item' }).click();
      }
      await expect.poll(() => writes.map(({ key }) => key)).toEqual(['late']);
    });
  }

  for (const { what, place, shown } of [
    {
      what: 'in the side column',
      place: column,
      shown: (key: string, again?: boolean) =>
        running({ actions: [noResume, { ...close, key }] }, again ? 'checking' : undefined),
    },
    {
      what: 'in the panel',
      place: panel,
      shown: (key: string, again?: boolean) => merged({ actions: [{ ...close, key }] }, ...(again ? [said(20)] : [])),
    },
  ]) {
    test(`the question whether to close stays, and closes nothing, ${what}`, async ({ page, events }) => {
      await shows(page, shown('close-1'));
      await page.goto('/work-items/W-3');
      await expect.poll(events.open).toBe(1);
      await buttonOf(place(page), 'Close').click();
      const confirm = dialog(page).getByRole('button', { name: 'Close Work Item' });
      await confirm.focus();
      const writes = await answerWrites(page, accepted);
      const letGo = await showsLate(page, shown('close-2', true), 'actions', events.changed);
      await expect(confirm).toBeDisabled();
      await expect(confirm).toBeFocused();
      await confirm.click({ force: true });
      letGo();
      await expect(confirm).toBeEnabled();
      expect(writes).toEqual([]);
      await confirm.click();
      await expect.poll(() => writes.map(({ key }) => key)).toEqual(['close-2']);
    });
  }

  test('only what became of an action is announced', async ({ page }) => {
    await shows(page, handedOver({ actions: [resume, close] }));
    await page.goto('/work-items/W-3');
    let letGo = () => {};
    await decides(page, 'W-3/resume', async () => {
      letGo = await showsLate(page, running({ actions: [noResume, close] }), 'actions');
      return accepted;
    });
    await buttonOf(panel(page), 'Resume').click();
    await expect(heading(page)).toContainText('It runs');
    await expect(column(page)).toContainText('Loading…');
    await expect(page.getByRole('status')).toHaveCount(1);
    await expect(page.getByRole('status')).toContainText('Done, by Ann Nowak.');
    letGo();
    await expect(column(page)).not.toContainText('Loading');
    await expect(page.getByRole('status')).toHaveCount(1);
  });

  const warning = 'the budget of the Stage respond is used up, so this Review hands the work over.';
  const reviewable = (start: Partial<Schemas['ReviewStart']> = {}, more: Partial<Schemas['ActionList']> = {}) => ({
    actions: [resume, close],
    review_commit: commit,
    review_starts: [{ ...starts[0], verdict: 'changes_requested', ...start } satisfies Schemas['ReviewStart']],
    ...more,
  });
  const later = (list: Shown['list']): Shown => ({
    ...completed(list),
    timeline: [...completed().timeline, said(20)],
  });

  test('an open Review stays, and is not submitted', async ({ page, events }) => {
    await shows(page, completed(reviewable()));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await buttonOf(panel(page), 'Ask for changes').click();
    const text = dialog(page).getByRole('textbox', { name: 'Text' });
    await text.fill('Greet them by name.');
    await text.evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(6, 10));
    await expect(dialog(page)).toContainText('Starts the Stage respond.');
    const submit = dialog(page).getByRole('button', { name: 'Submit the Review' });
    const place = await submit.boundingBox();
    const letGo = await showsLate(page, later(reviewable({ warning })), 'actions', events.changed);
    const writes = await answerWrites(page, accepted);
    await expect(submit).toBeDisabled();
    await expect(dialog(page)).toContainText('Loading what each starts');
    await expect(dialog(page)).not.toContainText('Starts the Stage', { useInnerText: true });
    const verdict = dialog(page).getByRole('radio', { name: 'Request changes' });
    await expect(verdict).toBeChecked();
    await expect(verdict).toHaveAccessibleDescription('');
    await expect(dialog(page)).toContainText(commit.slice(0, 12));
    await expect(text).toBeFocused();
    expect(await text.evaluate((field: HTMLTextAreaElement) => [field.selectionStart, field.selectionEnd])).toEqual([
      6, 10,
    ]);
    expect(await submit.boundingBox()).toEqual(place);
    await submit.focus();
    await page.keyboard.press('Enter');
    await submitAnyway(submit);
    await expect(submit).toBeFocused();
    letGo();
    await expect(submit).toBeEnabled();
    await expect(submit).toBeFocused();
    await expect(dialog(page)).toContainText(warning.slice(1));
    await expect(dialog(page)).not.toContainText('Loading');
    expect(writes).toEqual([]);
    await page.keyboard.press('Enter');
    await expect.poll(() => writes.map(({ body }) => body)).toMatchObject([{ commit, text: 'Greet them by name.' }]);
  });

  test('"Ask for changes" opens the Review, which waits', async ({ page, events }) => {
    await shows(page, completed(reviewable()));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await expect(buttonOf(panel(page), 'Ask for changes')).toBeEnabled();
    const letGo = await showsLate(page, later(reviewable({ warning })), 'actions', events.changed);
    await expect(column(page)).toContainText('Loading…');
    await buttonOf(panel(page), 'Ask for changes').click();
    const submit = dialog(page).getByRole('button', { name: 'Submit the Review' });
    await expect(submit).toBeDisabled();
    await expect(dialog(page)).toContainText('Loading what each starts');
    await expect(dialog(page)).not.toContainText('Starts the Stage', { useInnerText: true });
    letGo();
    await expect(submit).toBeEnabled();
    await expect(dialog(page)).toContainText(warning.slice(1));
  });

  test('a Review says when that cannot be read, and waits until it is', async ({ page, events }) => {
    await shows(page, completed(reviewable({}, { review_unread: 'no agent reads it now.' })));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await buttonOf(panel(page), 'Ask for changes').click();
    await expect(dialog(page)).toContainText('no agent reads it now.');
    await shows(page, later({ unreachable: failing }));
    await events.changed('W-3');
    await expect(dialog(page).getByRole('alert')).toContainText(failing);
    await expect(dialog(page)).not.toContainText(/Starts the Stage|no agent reads|Loading/);
    const submit = dialog(page).getByRole('button', { name: 'Submit the Review' });
    await expect(submit).toBeDisabled();
    await expect(dialog(page).getByRole('radio', { name: 'Request changes' })).toBeChecked();
    await shows(page, later(reviewable()));
    await dialog(page).getByRole('button', { name: 'Try again' }).click();
    await expect(submit).toBeEnabled();
    await expect(dialog(page)).toContainText('Starts the Stage respond.');
    await expect(dialog(page).getByRole('alert')).toHaveCount(0);
  });

  const unavailable = 'the Code Host cannot be reached now, so the actions of the Workflow are missing here.';
  const waits = 'it starts once the Stage lint has ended.';
  const used = 'the Stage used up its runs.';
  const again = /The timeline tells when something that waited did not start/;
  const impossible = declared('redraft', { admissible: false, merged: true, reason: 'it was merged.' });
  for (const { what, shown, texts, path = 'actions', hindered } of [
    { what: 'missing actions', shown: idle({ actions: [close], unavailable }), texts: [unavailable] },
    { what: 'nothing to choose', shown: idle({ actions: [close] }), texts: [/The Workflow declares no action/] },
    {
      what: 'a Review that moves the work on',
      shown: idle({ actions: [close], review_commit: commit, review_starts: starts }),
      texts: [/can still move the work on/],
    },
    {
      what: 'what a choice stops and waits for',
      shown: idle({ actions: [declared('polish', { note: waits, warning: used }), close] }),
      texts: [waits, used, again],
    },
    {
      what: 'why no changes can be asked for',
      shown: completed({ actions: [close], review_unavailable: outage }),
      texts: [outage],
      hindered: { name: 'Ask for changes', reason: 'What you can do now is not known' },
    },
    {
      what: 'what a resume starts',
      shown: handedOver({ actions: [resume, close] }),
      texts: ['Starts a new Attempt at the Stage drafting.'],
    },
    {
      what: 'what the side column says of all actions',
      shown: {
        ...running({ actions: [impossible, declared('polish', { note: waits }), close], unavailable }),
        item: { state: 'running', merged: true, change_proposal: proposal },
      },
      texts: [/merged, so the disabled actions/, waits, again, unavailable],
    },
    {
      what: 'why no Workflow starts',
      shown: {
        item: { state: 'not_started' },
        starts: [{ name: 'delivery', admissible: false, reason: used, key: '1' }],
      },
      texts: [used],
      path: 'workflows',
    },
  ] satisfies {
    what: string;
    shown: Shown;
    texts: (string | RegExp)[];
    path?: 'actions' | 'workflows';
    /** The button of the panel that cannot be used once the read failed, and why. */
    hindered?: { name: string; reason: string };
  }[]) {
    test(`nobody sees what was so before, and it goes when the read fails: ${what}`, async ({ page, events }) => {
      const at = (from: number): Shown => ({ ...shown, timeline: [...(shown.timeline ?? []), said(from)] });
      // The header and the timeline have the same icon for a Human Handoff.
      const icon = panel(page).or(column(page)).locator('.lucide-triangle-alert');
      const seen = async (visible: boolean) => {
        for (const text of texts) {
          await expect(main(page).getByText(text)).toBeVisible({ visible });
        }
        await expect(icon.filter({ visible: true })).toHaveCount(
          visible && texts.includes(used) && path === 'actions' ? 1 : 0,
        );
      };
      await shows(page, shown);
      await page.goto('/work-items/W-3');
      await expect.poll(events.open).toBe(1);
      await seen(true);
      const letGo = await showsLate(page, at(20), path, events.changed);
      await seen(false);
      letGo();
      await seen(true);
      await shows(page, {
        ...at(20),
        timeline: [...(at(20).timeline ?? []), said(21)],
        list: { unreachable: failing },
      });
      await page.route('**/api/work-items/W-3/workflows', (route) =>
        route.fulfill({ status: 500, json: { error: failing } }),
      );
      await events.changed('W-3');
      await expect(main(page).getByRole('alert').first()).toContainText(failing);
      for (const text of texts) {
        await expect(main(page).getByText(text)).toHaveCount(0);
      }
      if (hindered) {
        await expectHindered(buttonOf(panel(page), hindered.name), hindered.reason);
        // The side column has a heading with the same words.
        await expect(panel(page).getByText(hindered.reason)).toBeVisible();
      }
    });
  }

  test('a text for an action that went says nothing of before when the read fails', async ({ page, events }) => {
    await shows(page, idle({ actions: [declared('polish', { input: 'optional', note: waits }), implement, close] }));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await (await openText(page, 'polish')).fill('Mind the commas.');
    await shows(page, idle({ actions: [implement, close] }, { timeline: [...drafted, said(20)] }));
    await events.changed('W-3');
    await expect(column(page).getByText('this action is not offered now.')).toBeVisible();
    await expect(page.getByText(waits)).toHaveCount(0);
    await shows(page, {
      ...idle({ actions: [] }),
      timeline: [...drafted, said(20), said(21)],
      list: { unreachable: failing },
    });
    await events.changed('W-3');
    await expect(panel(page).getByRole('alert')).toContainText(failing);
    await expect(page.getByText('this action is not offered now.')).toHaveCount(0);
    await expect(column(page).getByRole('textbox', { name: /polish/ })).toHaveValue('Mind the commas.');
  });

  for (const { known, review } of [
    { known: 'what it starts', review: { review_commit: commit, review_starts: starts } },
    { known: 'that nobody can tell its commit', review: { review_unavailable: outage } },
  ]) {
    for (const { from, place, before, actions } of [
      {
        from: 'running',
        place: column,
        before: (list: Schemas['ActionList']) => running(list),
        actions: [implement, close],
      },
      {
        from: 'idle',
        place: panel,
        before: (list: Schemas['ActionList']) => idle(list),
        actions: [{ ...implement, admissible: false, reason: early }, close],
      },
    ]) {
      test(`"Give a Review" keeps its place and the focus, from ${from} to idle, with ${known}`, async ({
        page,
        events,
      }) => {
        const early = [{ ...implement, admissible: false, reason: 'a Stage runs.' }, close];
        // One that was begun can be opened whatever is known.
        await shows(page, before({ actions: early, review_commit: commit, review_starts: starts }));
        await page.goto('/work-items/W-3');
        await expect.poll(events.open).toBe(1);
        await (await openReview(page)).getByRole('textbox', { name: 'Text' }).fill('Greet them.');
        await page.keyboard.press('Escape');
        const list = before({ actions: early, ...review });
        await shows(page, { ...list, timeline: [...(list.timeline ?? []), said(20)] });
        await events.changed('W-3');
        await expect(page.getByRole('region', { name: 'Timeline' })).toContainText('It reads well.');
        await expect(main(page).getByText('Loading…')).toHaveCount(0);
        const button = buttonOf(place(page), 'Give a Review');
        await expect(button).toBeEnabled();
        await button.focus();
        const after = idle({ actions, ...review }, { timeline: [...drafted, said(20), said(21)] });
        const letGo = await showsLate(page, after, 'actions', events.changed);
        await expect(panel(page)).toContainText('Loading…');
        await expect(button).toBeFocused();
        letGo();
        await expect(panel(page)).not.toContainText('Loading');
        await expect(button).toBeFocused();
        await expect(buttonOf(main(page), 'Give a Review')).toHaveCount(1);
      });
    }
  }

  test('"Give a Review" keeps the place that it had last, and not one in the panel from before', async ({
    page,
    events,
  }) => {
    const review = { review_commit: commit, review_starts: starts };
    const impossible = { ...implement, admissible: false, reason: early };
    await shows(page, idle({ actions: [impossible, close], ...review }));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await expect(buttonOf(panel(page), 'Give a Review')).toBeEnabled();
    await shows(page, running({ actions: [impossible, close], ...review }));
    await events.changed('W-3');
    await expectNoPanel(page);
    await expect(main(page).getByText('Loading…')).toHaveCount(0);
    const button = buttonOf(column(page), 'Give a Review');
    await expect(button).toBeEnabled();
    await button.focus();
    const after = idle({ actions: [implement, close], ...review }, { timeline: [...drafted, said(20)] });
    const letGo = await showsLate(page, after, 'actions', events.changed);
    await expect(panel(page)).toContainText('Loading…');
    await expect(button).toBeFocused();
    await expect(buttonOf(main(page), 'Give a Review')).toHaveCount(1);
    letGo();
    await expect(panel(page)).not.toContainText('Loading');
    await expect(button).toBeFocused();
    await expect(buttonOf(main(page), 'Give a Review')).toHaveCount(1);
  });

  test('no Workflow starts', async ({ page, events }) => {
    const offered = (key: string) => [{ name: 'delivery', admissible: true, key }];
    await shows(page, { ...completed(), starts: offered('start-1') });
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
    const again = { ...later(completed().list), starts: offered('start-2') };
    const letGo = await showsLate(page, again, 'workflows', events.changed);
    const writes = await answerWrites(page, accepted);
    const start = page.getByRole('button', { name: 'Start', exact: true });
    await expect(start).toBeDisabled();
    await start.click({ force: true });
    await submitAnyway(start);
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
    what: 'after the merge',
    shown: (list: Schemas['ActionList']) =>
      idle(list, { item: { state: 'idle', merged: true, change_proposal: proposal } }),
    place: panel,
    name: 'Close',
  },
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
  await events.changed('W-3');
  await expect(heading(page)).toContainText('Add a farewell');
  await expect(dialog(page)).toHaveCount(0);
  await expect(buttonOf(column(page), 'Close')).toBeFocused();

  const review = await openReview(page);
  await shows(page, running(list, 'responding'));
  await events.changed('W-3');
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
  await events.changed('W-3');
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
  await events.changed('W-3');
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
    await events.changed('W-3');
    await expect(buttonOf(column(page), 'Reopen')).toBeEnabled();
    await expect(buttonOf(main(page), 'Give a Review')).toHaveCount(0);
  });

  test('so the Review is of the commit that the page has now', async ({ page, events }) => {
    await ask(page);
    await expect.poll(events.open).toBe(1);
    const list = { actions: [close], review_commit: newer, review_starts: starts };
    await shows(page, { ...completed(list), timeline: [...completed().timeline, ...run('checks', { from: 20 })] });
    await events.changed('W-3');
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
  await events.changed('W-3');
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

test('why no Review can be given stands once beside "Ask for changes", and a draft can still be reached', async ({
  page,
  events,
}) => {
  await shows(page, completed());
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  await expect(buttonOf(column(page), 'Give a Review')).toBeEnabled();
  await shows(page, completed({ actions: [resume, close], review_unavailable: outage }));
  await page.reload();
  await expectHindered(buttonOf(panel(page), 'Ask for changes'), outage);
  await expect(page.getByText(outage)).toHaveCount(1);
  await expect(buttonOf(column(page), 'Give a Review')).toHaveCount(0);

  await shows(page, completed());
  await page.reload();
  await expect.poll(events.open).toBe(1);
  const review = await openReview(page);
  await review.getByRole('textbox', { name: 'Text' }).fill('Greet them.');
  await review.getByRole('button', { name: 'Back' }).click();
  const list = { actions: [resume, close], review_unavailable: outage };
  await shows(page, { ...completed(list), timeline: [...completed().timeline, ...run('checks', { from: 20 })] });
  await events.changed('W-3');
  await expectHindered(buttonOf(panel(page), 'Ask for changes'), outage);
  await expect(buttonOf(column(page), 'Give a Review')).toBeEnabled();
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
  test(`Workflows that ${what} are told only where one can start`, async ({ page, events }) => {
    const section = column(page).getByRole('region', { name: 'Start a Workflow' });
    const change = async (shown: Shown, title: string) => {
      await shows(page, { ...shown, item: { ...shown.item, title } });
      await page.route('**/api/work-items/W-3/workflows', (route) => route.fulfill(answer));
      await events.changed('W-3');
      await expect(heading(page)).toContainText(title);
    };
    await shows(page, completed());
    await page.route('**/api/work-items/W-3/workflows', (route) => route.fulfill(answer));
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    // The page knows it from here on, wherever it does not say so.
    await expect(section).toContainText(says);
    await change(running({ actions: [close] }), 'An agent works');
    await expect(section).toHaveCount(0);
    await change(idle({ actions: [close] }), 'It waits for a person');
    await expect(section).toHaveCount(0);
    await change({ ...completed(), item: { ...completed().item, merged: true } }, 'It was merged');
    await expect(section).toHaveCount(0);
    await expect(page.getByText(says)).toHaveCount(0);
    await change({ ...completed(), item: { state: 'dormant' } }, 'It is dormant');
    await expect(section).toContainText(says);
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
  await events.changed('W-3');
  await send('R2');
  await expect.poll(() => writes.map(({ body }) => body)).toMatchObject([{ target: 'R1' }, { target: 'R2' }]);
  expect(writes[0]?.key).toMatch(/\S/);
  expect(writes[1]?.key).not.toBe(writes[0]?.key);
});

test('an action without words has no gap under its button', async ({ page }) => {
  await shows(page, running({ actions: [declared('polish', { description: undefined }), close] }));
  await page.goto('/work-items/W-3');
  const button = buttonOf(column(page), 'polish');
  const form = column(page)
    .locator('form')
    .filter({ has: page.getByRole('button', { name: 'polish' }) });
  expect((await form.boundingBox())?.height).toBe((await button.boundingBox())?.height);
});
