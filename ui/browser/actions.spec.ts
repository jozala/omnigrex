import type { Locator, Page } from '@playwright/test';
import { answer, answerWrites, expect, type Schemas, test } from './api';
import { openReview, openText } from './forms';

// M9 slice U4, moving work forward (UI-Q10, Q11, Q12, Q26, Q40, Q41, Q45; M9 plan sections 2.4 and 4.1).
// The scenarios of internal/scenario/configurabletarget cover what the API answers.
// A button has the name of its action, and a text field the name of the action or of what it takes.

type Action = Schemas['Action'];
type ActionList = Schemas['ActionList'];

const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
// Carl uses the page.
const me: Schemas['Person'] = { user: 'cberg77', name: 'Carl Berg', first_seen_at: '2026-12-01T08:00:00Z' };
const accepted: Schemas['ActionResult'] = { accepted: true, by: { kind: 'user', name: me.name } };
const at = '2026-12-20T09:00:00Z';
const reviewed = '0b5e7c1d2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c';
const pushed = 'c7b6a5f4e3d2c1b0a9f8e7d6c5b4a3f2d1c7e5b0';

const pageIn = (
  state: Schemas['WorkItemState'],
  timeline: Schemas['TimelineEntry'][] = [],
): Schemas['WorkItemPage'] => ({
  work_item: { reference: 'W-1', title: 'Greet them', repository: 'acme/widgets', workflow: 'delivery', state },
  timeline,
  plan_revisions: [],
});

const resume: Action = { kind: 'resume', admissible: false, reason: 'the work is active.', key: 'resume-1' };
const close: Action = { kind: 'close', admissible: true, key: 'close-1' };
const reopen: Action = { kind: 'reopen', admissible: false, reason: 'W-1 is not closed.', key: 'reopen-1' };
const polish: Action = {
  kind: 'declared',
  name: 'polish',
  description: 'Improves the wording once more.',
  input: 'optional',
  admissible: true,
  key: 'polish-1',
};
const translate: Action = {
  kind: 'declared',
  name: 'translate',
  description: 'Translates the greeting.',
  input: 'required',
  admissible: true,
  key: 'translate-1',
};
const revisit: Action = {
  kind: 'declared',
  name: 'revisit',
  description: 'Looks at the greeting again.',
  input: 'none',
  admissible: false,
  reason: 'the Work Item is in Human Handoff.',
  key: 'revisit-1',
};

async function show(
  page: Page,
  state: Schemas['WorkItemState'],
  list: ActionList,
  timeline?: Schemas['TimelineEntry'][],
) {
  await answer(page, { me, pages: [pageIn(state, timeline)], actions: { 'W-1': list } });
}

const button = (page: Page, name: string | RegExp) => page.getByRole('button', { name, exact: true });
const field = (page: Page, name: RegExp) => page.getByRole('textbox', { name });

/** Whether a person sees one of the elements of locator now without scrolling. */
const seenNow = (locator: Locator) =>
  locator.evaluateAll((elements) =>
    elements.some((element) => {
      const { top, bottom, width } = element.getBoundingClientRect();
      return width > 0 && top >= 0 && bottom <= window.innerHeight;
    }),
  );

test('inadmissible-action-disabled-with-reason', async ({ page }) => {
  await show(page, 'idle', { actions: [polish, revisit, translate, resume, close, reopen] });
  const writes = await answerWrites(page, accepted, accepted);
  await page.goto('/work-items/W-1');

  // The label of an action is its name, beside what it does (UI-Q11).
  await expect(button(page, 'polish')).toBeEnabled();
  await expect(page.getByText('Improves the wording once more.')).toBeVisible();
  await expect(button(page, 'translate')).toBeVisible();
  await expect(page.getByText('Translates the greeting.')).toBeVisible();
  // One that is not admissible is there with its reason, and cannot be used (UI-Q12).
  await expect(button(page, 'revisit')).toBeDisabled();
  await expect(page.getByText('Looks at the greeting again.')).toBeVisible();
  await expect(page.getByText('the Work Item is in Human Handoff.')).toBeVisible();

  // Each has the text field that its input asks for.
  await expect(field(page, /revisit/i)).toHaveCount(0);
  await openText(page, 'polish');
  await field(page, /polish/i).fill('Mention the licence, too.');
  await button(page, 'polish').click();
  await expect
    .poll(() => writes)
    .toEqual([
      { path: '/api/work-items/W-1/actions/polish', key: 'polish-1', body: { text: 'Mention the licence, too.' } },
    ]);

  // Without the text that it requires, nothing is sent.
  await button(page, 'translate').click({ force: true });
  await field(page, /translate/i).fill('Into Polish.');
  await button(page, 'translate').click();
  await expect
    .poll(() => writes.slice(1))
    .toEqual([{ path: '/api/work-items/W-1/actions/translate', key: 'translate-1', body: { text: 'Into Polish.' } }]);
});

test('a refused action says why', async ({ page }) => {
  await show(page, 'idle', { actions: [polish, resume, close, reopen] });
  await answerWrites(page, { accepted: false, reason: 'Attempt 2 of the Work Item is active.' });
  await page.goto('/work-items/W-1');
  await openText(page, 'polish');
  await field(page, /polish/i).fill('Mention the licence, too.');
  await button(page, 'polish').click();

  await expect(page.getByRole('alert')).toContainText('Attempt 2 of the Work Item is active.');
});

test('handoff-resumed-with-note', async ({ page }) => {
  // A phone, on which the page of a Work Item is long (UI-Q45).
  await page.setViewportSize({ width: 390, height: 844 });
  const said: Schemas['TimelineEntry'][] = Array.from({ length: 40 }, (_, index) => ({
    kind: 'message',
    at,
    author: ann,
    text: `Note ${index} about the greeting, which is long enough for more than one line of a phone.`,
  }));
  const handoff: Schemas['TimelineEntry'] = {
    kind: 'human_handoff',
    at,
    author: { kind: 'omnigrex', name: 'Omnigrex' },
    attempt: 1,
    cause: 'The agent needs a human decision.',
    text: 'The name of the file is open.',
  };
  const resumable: Action = { kind: 'resume', admissible: true, key: 'resume-1' };
  await show(page, 'human_handoff', { actions: [revisit, resumable, close, reopen] }, [...said, handoff]);
  const writes = await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');

  // Beside the button a person reads why the work stopped, and what the agent said (UI-Q40).
  await expect(button(page, 'Resume')).toBeEnabled();
  await button(page, 'Resume').scrollIntoViewIfNeeded();
  await expect.poll(() => seenNow(page.getByText('The agent needs a human decision.'))).toBe(true);
  await expect.poll(() => seenNow(page.getByText('The name of the file is open.'))).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

  await field(page, /note/i).fill('Call it *welcome.txt*.');
  await show(page, 'running', { actions: [revisit, { ...resume, key: 'resume-2' }, close, reopen] });
  await button(page, 'Resume').click();
  await expect
    .poll(() => writes)
    .toEqual([{ path: '/api/work-items/W-1/resume', key: 'resume-1', body: { note: 'Call it *welcome.txt*.' } }]);
  // The page then shows the Work Item as it is now.
  await expect(page.getByText('Running', { exact: true })).toBeVisible();
  await expect(page.getByText('The agent needs a human decision.')).toHaveCount(0);
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('second-click-shows-first-actor', async ({ page }) => {
  await show(page, 'idle', { actions: [polish, resume, close, reopen] });
  const writes = await answerWrites(page, { accepted: true, by: ann });
  await page.goto('/work-items/W-1');
  await expect(button(page, 'polish')).toBeEnabled();

  // Ann ran it meanwhile, which this page does not show yet.
  const running = { ...polish, admissible: false, reason: 'a Stage is running.', key: 'polish-2' };
  await show(page, 'running', { actions: [running, resume, close, reopen] });
  await button(page, 'polish').click();

  await expect(page.getByRole('status').or(page.getByRole('alert')).filter({ hasText: 'Ann Nowak' })).toBeVisible();
  await expect(page.getByText('a Stage is running.')).toBeVisible();
  await expect(button(page, 'polish')).toBeDisabled();
  expect(writes.map(({ key }) => key)).toEqual(['polish-1']);
});

test('a Work Item is closed and reopened', async ({ page }) => {
  await show(page, 'completed', { actions: [resume, close, reopen] });
  const writes = await answerWrites(page, accepted, accepted);
  await page.goto('/work-items/W-1');
  await expect(button(page, /^close/i)).toBeEnabled();

  const closed = 'W-1 is closed already.';
  await show(page, 'closed', {
    actions: [
      resume,
      { ...close, admissible: false, reason: closed },
      { kind: 'reopen', admissible: true, key: 'reopen-2' },
    ],
  });
  await button(page, /^close/i).click();
  await expect(button(page, /^reopen/i)).toBeEnabled();
  await expect(page.getByText('Closed', { exact: true })).toBeVisible();

  await show(page, 'idle', { actions: [resume, { ...close, key: 'close-3' }, { ...reopen, key: 'reopen-3' }] });
  await button(page, /^reopen/i).click();
  await expect(button(page, /^close/i)).toBeEnabled();
  expect(writes.map(({ path, key }) => ({ path, key }))).toEqual([
    { path: '/api/work-items/W-1/close', key: 'close-1' },
    { path: '/api/work-items/W-1/reopen', key: 'reopen-2' },
  ]);
});

for (const state of ['running', 'waiting_for_input', 'idle'] as const) {
  test(`closing ${state} work asks first`, async ({ page }) => {
    await show(page, state, { actions: [close] });
    const writes = await answerWrites(page, accepted);
    await page.goto('/work-items/W-1');
    await button(page, 'Close').click();
    const dialog = page.getByRole('dialog', { name: 'Close W-1?' });
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText('cancels the active Attempt');
    await expect(dialog).toContainText('stops any agent working on it');
    await expect(dialog).toContainText('Reopening starts nothing');
    await expect(dialog).toContainText('resuming begins a new Attempt');
    expect(writes).toEqual([]);
    await dialog.getByRole('button', { name: 'Keep open' }).click();
    await expect(dialog).not.toBeVisible();
    expect(writes).toEqual([]);
    await expect(button(page, 'Close')).toBeFocused();

    await button(page, 'Close').click();
    await dialog.getByRole('button', { name: 'Close Work Item', exact: true }).click();
    await expect(dialog).not.toBeVisible();
    await expect.poll(() => writes).toEqual([{ path: '/api/work-items/W-1/close', key: 'close-1', body: null }]);
  });
}

for (const state of ['not_started', 'human_handoff', 'completed', 'cancelled', 'dormant'] as const) {
  test(`closing ${state} work stays one click`, async ({ page }) => {
    await show(page, state, { actions: [close] });
    const writes = await answerWrites(page, accepted);
    await page.goto('/work-items/W-1');
    await button(page, 'Close').click();
    await expect.poll(() => writes.length).toBe(1);
    await expect(page.getByRole('dialog')).not.toBeVisible();
  });
}

test('a refused close is reported after confirmation and leaves the work active', async ({ page }) => {
  await show(page, 'running', { actions: [close] });
  const reason = 'W-1 changed since this action was offered. Try again.';
  const writes = await answerWrites(page, { accepted: false, reason });
  await page.goto('/work-items/W-1');
  await button(page, 'Close').click();
  const dialog = page.getByRole('dialog', { name: 'Close W-1?' });
  await dialog.getByRole('button', { name: 'Close Work Item', exact: true }).click();
  await expect(dialog).not.toBeVisible();
  await expect(page.getByRole('alert')).toContainText(reason);
  await expect(page.getByText('Running', { exact: true })).toBeVisible();
  expect(writes).toEqual([{ path: '/api/work-items/W-1/close', key: 'close-1', body: null }]);
  // Retrying an action that was not accepted still asks before it sends anything.
  await button(page, 'Close').click();
  await expect(dialog).toBeVisible();
  expect(writes).toHaveLength(1);
  await dialog.getByRole('button', { name: 'Keep open' }).click();
  expect(writes).toHaveLength(1);
});

test('closing active work by keyboard on a phone, with a retry', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await show(page, 'running', { actions: [close] });
  const writes = await answerWrites(page, 'Omnigrex did not answer.', accepted);
  await page.goto('/work-items/W-1');
  const trigger = button(page, 'Close');
  await trigger.focus();
  await page.keyboard.press('Enter');
  const dialog = page.getByRole('dialog', { name: 'Close W-1?' });
  const keep = dialog.getByRole('button', { name: 'Keep open' });
  const confirm = dialog.getByRole('button', { name: 'Close Work Item', exact: true });
  await expect(keep).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(dialog).not.toBeVisible();
  await expect(trigger).toBeFocused();
  expect(writes).toEqual([]);

  await page.keyboard.press('Enter');
  await page.keyboard.press('Tab');
  await expect(confirm).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await expect(keep).toBeFocused();
  await expect.poll(() => seenNow(keep)).toBe(true);
  await expect.poll(() => seenNow(confirm)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
  await page.keyboard.press('Tab');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('alert')).toContainText('Omnigrex did not answer.');
  await trigger.click();
  await confirm.click();
  await expect.poll(() => writes.map(({ key }) => key)).toEqual(['close-1', 'close-1']);
});

test('while the Code Host is away only what needs it cannot be done', async ({ page }) => {
  const check: Action = {
    ...polish,
    name: 'check',
    description: 'Checks the Change Proposal.',
    admissible: false,
    reason: 'the Code Host cannot be reached now, which this action needs. Try again later.',
    key: 'check-1',
  };
  const unknown = 'The Code Host cannot be reached now, so nobody knows which commit a Review judges. Try again later.';
  await show(page, 'idle', { actions: [check, polish, resume, close, reopen], review_unavailable: unknown });
  const writes = await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');

  await expect(button(page, 'check')).toBeDisabled();
  await expect(page.getByText('the Code Host cannot be reached now, which this action needs.')).toBeVisible();
  await expect(button(page, /^close/i)).toBeEnabled();
  // The page says why a person cannot open the form.
  await expect(page.getByText(unknown)).toBeVisible();
  await expect(button(page, 'Give a Review')).toBeDisabled();
  await expect(button(page, 'Give a Review')).toHaveAccessibleDescription(unknown);

  await button(page, 'polish').click();
  await expect.poll(() => writes.map(({ key }) => key)).toEqual(['polish-1']);
});

test('the page says when the declared actions are missing', async ({ page }) => {
  const missing =
    'The Code Host cannot be reached now, so the actions of the Workflow are missing here. Try again later.';
  const away = { ...resume, reason: 'the Code Host cannot be reached now, which a resume needs. Try again later.' };
  const handoff: Schemas['TimelineEntry'] = {
    kind: 'human_handoff',
    at,
    author: { kind: 'omnigrex', name: 'Omnigrex' },
    attempt: 1,
  };
  await show(page, 'human_handoff', { actions: [away, close, reopen], unavailable: missing }, [handoff]);
  await page.goto('/work-items/W-1');

  await expect(button(page, 'Resume')).toBeDisabled();
  await expect(page.getByText('the Code Host cannot be reached now, which a resume needs.')).toBeVisible();
  await expect(button(page, /^close/i)).toBeEnabled();
  await expect(page.getByText(missing)).toBeVisible();
});

test('ui-review-starts-fix-stage', async ({ page }) => {
  await show(page, 'idle', { actions: [resume, close, reopen], review_commit: reviewed });
  const moved = 'the Change Proposal is at another commit than the one that you reviewed.';
  const writes = await answerWrites(
    page,
    'The Code Host cannot be reached now.',
    { accepted: false, reason: moved },
    accepted,
  );
  await page.goto('/work-items/W-1');

  // The form tells which commit the person reviews.
  const form = await openReview(page);
  await expect(form).toContainText(reviewed.slice(0, 12));
  await expect(form.getByRole('radio', { name: /approve/i })).toBeVisible();
  await expect(form.getByRole('radio', { name: /comment/i })).toBeVisible();
  await form.getByRole('radio', { name: /changes/i }).check();
  await form.getByRole('textbox', { name: /^(text|review)/i }).fill('Greet them by name.');
  await form.getByRole('button', { name: /add.*comment/i }).click();
  await form.getByRole('textbox', { name: /^file/i }).fill('docs/greeting.md');
  await form.getByLabel(/^line/i).fill('12');
  await form.getByRole('textbox', { name: /^comment/i }).fill('Say this in one sentence.');
  const submit = form.getByRole('button', { name: /submit|send/i });
  const review = (commit: string) => ({
    verdict: 'changes_requested',
    text: 'Greet them by name.',
    commit,
    comments: [
      { path: 'docs/greeting.md', start_line: 12, line: 12, side: 'after', text: 'Say this in one sentence.' },
    ],
  });

  // A submission that failed keeps what was written, and is sent again as the same one.
  await submit.click();
  await expect(page.getByRole('alert')).toContainText('The Code Host cannot be reached now.');
  await expect(form.getByRole('textbox', { name: /^(text|review)/i })).toHaveValue('Greet them by name.');
  await show(page, 'idle', { actions: [resume, close, reopen], review_commit: pushed });
  await submit.click();
  // So does one that was refused, and the form tells the commit that there is now.
  await expect(page.getByRole('alert')).toContainText(moved);
  await expect(form.getByRole('textbox', { name: /^(text|review)/i })).toHaveValue('Greet them by name.');
  await expect(form).toContainText(pushed.slice(0, 12));
  await submit.click();
  await expect
    .poll(() => writes.map(({ path, body }) => ({ path, body })))
    .toEqual([
      { path: '/api/work-items/W-1/reviews', body: review(reviewed) },
      { path: '/api/work-items/W-1/reviews', body: review(reviewed) },
      { path: '/api/work-items/W-1/reviews', body: review(pushed) },
    ]);
  expect(writes[0]?.key).toMatch(/\S/);
  expect(writes[1]?.key).toBe(writes[0]?.key);
  // The Review was given, so the dialog closes, and the form is empty again.
  await expect(form).toHaveCount(0);
  await openReview(page);
  await expect(form.getByRole('textbox', { name: /^(text|review)/i })).toHaveValue('');
});

test('without a Change Proposal there is no form for a Review', async ({ page }) => {
  await show(page, 'idle', { actions: [resume, close, reopen] });
  await page.goto('/work-items/W-1');
  await expect(button(page, /^close/i)).toBeEnabled();
  await expect(button(page, 'Give a Review')).toHaveCount(0);
});
