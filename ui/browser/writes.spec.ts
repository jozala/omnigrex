import { answer, answerWrites, expect, type Schemas, test } from './api';
import { leaveReview, openReview, openText } from './forms';

// What the acceptance scenarios of actions.spec.ts leave open: what a person wrote and the key of a submission outlive
// what goes wrong, and one click is one write.

const page1 = (
  state: Schemas['WorkItemState'],
  timeline: Schemas['TimelineEntry'][] = [],
): Schemas['WorkItemPage'] => ({
  work_item: { reference: 'W-1', title: 'Greet them', repository: 'acme/widgets', state },
  timeline,
  plan_revisions: [],
});
const accepted: Schemas['ActionResult'] = { accepted: true, by: { kind: 'user', name: 'Ann Nowak' } };
const polish: Schemas['Action'] = {
  kind: 'declared',
  name: 'polish',
  input: 'optional',
  admissible: true,
  key: 'polish-1',
};
const resume: Schemas['Action'] = { kind: 'resume', admissible: true, key: 'resume-1' };
const handoff: Schemas['TimelineEntry'] = {
  kind: 'human_handoff',
  at: '2026-12-20T09:00:00Z',
  author: { kind: 'omnigrex', name: 'Omnigrex' },
  attempt: 1,
};
const close: Schemas['Action'] = { kind: 'close', admissible: true, key: 'close:0' };
const reopen: Schemas['Action'] = { kind: 'reopen', admissible: true, key: 'reopen:1' };
/** The icon beside what a person should know before the click, which nothing else on these pages has. */
const warningSign = 'svg.lucide-triangle-alert';

test('a double click sends one write', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  let sent = 0;
  await page.route('**/actions/polish', async (route) => {
    sent++;
    await new Promise((resolve) => setTimeout(resolve, 300));
    await route.fulfill({ json: accepted });
  });
  await page.goto('/work-items/W-1');
  // Both clicks come before the page can show the first one.
  await page.getByRole('button', { name: 'polish', exact: true }).evaluate((button: HTMLElement) => {
    button.click();
    button.click();
  });
  await expect(page.getByText('Sending…')).toBeVisible();
  await expect(page.getByText('Sending…')).toHaveCount(0);
  expect(sent).toBe(1);
});

test('a refused action keeps what the person wrote, also when it is not possible any more', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  await answerWrites(page, { accepted: false, reason: 'the work is completed.' });
  await page.goto('/work-items/W-1');
  await (await openText(page, 'polish')).fill('Mention the licence.');
  const over = { ...polish, admissible: false, reason: 'no more.', key: 'polish-2' };
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': { actions: [over] } } });
  await page.getByRole('button', { name: 'polish', exact: true }).click();
  await expect(page.getByText('no more.')).toBeVisible();
  await expect(page.getByRole('alert')).toContainText('the work is completed.');
  await expect(page.getByRole('textbox', { name: /polish/ })).toHaveValue('Mention the licence.');
});

test('closing says what it does to active work', async ({ page }) => {
  const cancels = page.getByText('Closing cancels the active Attempt, and an agent that works on it stops.', {
    exact: true,
  });
  await answer(page, { pages: [page1('running')], actions: { 'W-1': { actions: [close] } } });
  await page.goto('/work-items/W-1');
  await expect(cancels).toBeVisible();
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': { actions: [close] } } });
  await page.reload();
  await expect(page.getByRole('button', { name: 'Close' })).toBeEnabled();
  await expect(cancels).toHaveCount(0);
});

test('a Review keeps its key until it is accepted, and other content has another', async ({ page }) => {
  const list = { actions: [reopen], review_commit: 'a'.repeat(40) };
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': list } });
  const writes = await answerWrites(page, 'Away.', 'Away.', accepted, accepted);
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  const give = async (text: string, count: number) => {
    await form.getByRole('radio', { name: 'Only comment' }).check();
    await form.getByRole('textbox', { name: 'Text' }).fill(text);
    await form.getByRole('button', { name: 'Submit the Review' }).click();
    await expect.poll(() => writes.length).toBe(count);
  };
  await give('First.', 1);
  await expect(page.getByRole('alert')).toContainText('Away.');
  await give('Second.', 2);
  await expect(page.getByRole('alert')).toContainText('Away.');
  await give('Second.', 3);
  await expect(form).toHaveCount(0);
  await openReview(page);
  await expect(form.getByRole('textbox', { name: 'Text' })).toHaveValue('');
  await give('Second.', 4);
  const [first, second, repeated, next] = writes.map(({ key }) => key);
  expect(repeated).toBe(second);
  expect(new Set([first, second, next]).size).toBe(3);
});

test('a Review that a person writes outlives another write', async ({ page }) => {
  const [before, after] = ['a'.repeat(40), 'b'.repeat(40)];
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish], review_commit: before } } });
  await answerWrites(page, accepted, accepted, accepted);
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  const text = form.getByRole('textbox', { name: 'Text' });
  await text.fill('Greet them by name.');
  await leaveReview(page);

  // The Change Proposal moved meanwhile, which the form says.
  await answer(page, { pages: [page1('running')], actions: { 'W-1': { actions: [polish], review_commit: after } } });
  await page.getByRole('button', { name: 'polish', exact: true }).click();
  await expect(page.getByText('Running', { exact: true })).toBeVisible();
  await openReview(page);
  await expect(form).toContainText('bbbbbbbbbbbb, which is newer than aaaaaaaaaaaa');
  await expect(text).toHaveValue('Greet them by name.');
  await leaveReview(page);

  // Then Omnigrex cannot list what is possible.
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { unreachable: 'Away.' } } });
  await openText(page, 'polish');
  await page.getByRole('button', { name: 'polish', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('Away.');
  await openReview(page);
  await expect(text).toHaveValue('Greet them by name.');
  await leaveReview(page);

  // Then it is back, without the Change Proposal.
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await openReview(page);
  await expect(form).toContainText('There is no Change Proposal now');
  await expect(text).toHaveValue('Greet them by name.');
});

test('what is written while a write is on its way was not sent and stays', async ({ page }) => {
  await answer(page, {
    pages: [page1('idle')],
    actions: { 'W-1': { actions: [polish], review_commit: 'a'.repeat(40) } },
  });
  let go = () => {};
  await page.route(/\/(polish|reviews)$/, async (route) => {
    await new Promise<void>((resolve) => {
      go = resolve;
    });
    await route.fulfill({ json: accepted });
  });
  await page.goto('/work-items/W-1');
  for (const { button, open } of [
    { button: 'polish', open: () => openText(page, 'polish') },
    {
      button: 'Submit the Review',
      open: async () => {
        const form = await openReview(page);
        await form.getByRole('radio', { name: 'Approve' }).check();
        return form.getByRole('textbox', { name: 'Text' });
      },
    },
  ]) {
    const text = await open();
    await text.fill('First.');
    await page.getByRole('button', { name: button, exact: true }).click();
    await expect(page.getByText('Sending…')).toBeVisible();
    await text.fill('First. And another thought.');
    go();
    await expect(page.getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' }).last()).toBeVisible();
    await expect(page.getByText('Sending…')).toHaveCount(0);
    await expect(text).toHaveValue('First. And another thought.');
  }
});

test('an answer to an earlier try is not taken for one to a changed text', async ({ page }) => {
  const list = { 'W-1': { actions: [polish] } };
  await answer(page, { pages: [page1('idle')], actions: list });
  const before: Schemas['ActionResult'] = { ...accepted, repeated: 'by_you' };
  const writes = await answerWrites(page, 'Away.', before, 'Away.', before);
  await page.goto('/work-items/W-1');
  const text = await openText(page, 'polish');
  const run = async (written: string) => {
    await text.fill(written);
    await page.getByRole('button', { name: 'polish', exact: true }).click();
  };
  await run('Say hello.');
  await expect(page.getByRole('alert')).toContainText('Away.');
  await run('Say goodbye.');
  await expect(page.getByRole('status')).toContainText('Omnigrex took what you sent then');
  await expect(text).toHaveValue('Say goodbye.');

  // The same text once more is what was accepted.
  await run('Say hello.');
  await expect(page.getByRole('alert')).toContainText('Away.');
  await run('Say hello.');
  await expect(page.getByRole('status')).toContainText('Done, by Ann Nowak.');
  await openText(page, 'polish');
  await expect(text).toHaveValue('');
  expect(new Set(writes.map(({ key }) => key))).toEqual(new Set(['polish-1']));
});

test('a note stays when somebody else resumed first, until the person clears it', async ({ page }) => {
  await answer(page, { pages: [page1('human_handoff', [handoff])], actions: { 'W-1': { actions: [resume] } } });
  // Somebody else has the same name.
  await answerWrites(page, { ...accepted, repeated: 'by_somebody_else' });
  await page.goto('/work-items/W-1');
  const note = page.getByRole('textbox', { name: /note/i });
  await note.fill('Call it welcome.txt.');
  const active = { ...resume, admissible: false, reason: 'the work is active.', key: 'resume-2' };
  await answer(page, { pages: [page1('running', [handoff])], actions: { 'W-1': { actions: [active] } } });
  await page.getByRole('button', { name: 'Resume' }).click();
  await expect(page.getByRole('status')).toContainText('Ann Nowak did this before you, so nothing changed now.');
  await expect(page.getByText('the work is active.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Resume' })).toBeDisabled();
  await expect(note).toHaveValue('Call it welcome.txt.');
  await note.fill('');
  await expect(note).toHaveCount(0);
});

test('a text stays when its action is not offered any more', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish, close] } } });
  await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');
  await (await openText(page, 'polish')).fill('Mention the licence.');
  const unavailable = 'the Code Host cannot be read, so the actions of the Workflow are missing here.';
  await answer(page, { pages: [page1('closed')], actions: { 'W-1': { actions: [reopen], unavailable } } });
  await page.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  await expect(page.getByText(unavailable)).toBeVisible();
  await expect(page.getByRole('button', { name: 'polish', exact: true })).toBeDisabled();
  await expect(page.getByRole('textbox', { name: /polish/ })).toHaveValue('Mention the licence.');
});

test('only what takes a text has a field for it', async ({ page }) => {
  // The only one is that for a comment.
  const fields = page.getByRole('main').getByRole('textbox');
  const revisit = { ...polish, name: 'revisit', input: 'none' as const, key: 'revisit-1' };
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': { actions: [revisit, resume] } } });
  await page.goto('/work-items/W-1');
  await expect(page.getByRole('button', { name: 'revisit' })).toBeEnabled();
  // The agent gets a note only after a Human Handoff.
  await expect(page.getByRole('button', { name: 'Resume' })).toBeEnabled();
  await expect(fields).toHaveCount(1);
  // So a click is all that they need, and opens no field.
  const writes = await answerWrites(page, accepted, accepted);
  for (const [index, name] of ['revisit', 'Resume'].entries()) {
    await page.getByRole('button', { name }).click();
    await expect.poll(() => writes.map(({ body }) => body)).toEqual(Array(index + 1).fill({}));
    await expect(page.getByText('Sending…')).toHaveCount(0);
  }
  await expect(fields).toHaveCount(1);

  const reason = 'a Turn of the ended Attempt 1 is still finishing. Try again once it has finished.';
  const list = { actions: [{ ...resume, admissible: false, reason }] };
  await answer(page, { pages: [page1('human_handoff', [handoff])], actions: { 'W-1': list } });
  await page.reload();
  await expect(page.getByText(reason)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Resume' })).toBeDisabled();
  await expect(fields).toHaveCount(1);
});

test('an outcome takes the focus when the button goes, and nobody is disturbed who writes', async ({ page }) => {
  const list = { actions: [close], review_commit: 'a'.repeat(40) };
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': list } });
  await answerWrites(page, accepted, accepted);
  await page.goto('/work-items/W-1');
  const text = page.getByRole('textbox', { name: 'Comment' });
  await text.focus();
  // The page reads again after the first click, and must not get the answers for the second one yet.
  const readAgain = Promise.all([
    page.waitForResponse('**/api/work-items/W-1'),
    page.waitForResponse('**/api/work-items/W-1/actions'),
  ]);
  await page.getByRole('button', { name: 'Close' }).evaluate((button: HTMLElement) => button.click());
  await page
    .getByRole('dialog')
    .getByRole('button', { name: 'Close Work Item', exact: true })
    .evaluate((button: HTMLElement) => button.click());
  const done = page.getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' });
  await expect(done).toBeVisible();
  await readAgain;
  await expect(text).toBeFocused();
  await answer(page, { pages: [page1('closed')], actions: { 'W-1': { actions: [reopen] } } });
  await page.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Close' })).toHaveCount(0);
  await expect(done).toBeFocused();
});

test('a comment needs more than spaces, and its file has none around it', async ({ page }) => {
  await answer(page, {
    pages: [page1('idle')],
    actions: { 'W-1': { actions: [close], review_commit: 'a'.repeat(40) } },
  });
  const writes = await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  await form.getByRole('radio', { name: 'Only comment' }).check();
  await form.getByRole('button', { name: 'Add a comment on a line' }).click();
  await form.getByLabel('Line').fill('3');
  const [file, comment] = [form.getByRole('textbox', { name: 'File' }), form.getByRole('textbox', { name: 'Comment' })];
  const submit = form.getByRole('button', { name: 'Submit the Review' });
  await file.fill('  ');
  await comment.fill('Say it once.');
  await submit.click();
  await expect(file).toBeFocused();
  await file.fill(' a.md ');
  await comment.fill('\n ');
  await submit.click();
  await expect(comment).toBeFocused();
  expect(writes).toEqual([]);
  await comment.fill('Say it once.');
  await submit.click();
  await expect.poll(() => writes.map(({ body }) => body)).toMatchObject([{ comments: [{ path: 'a.md' }] }]);
});

test('a page that cannot be read again keeps what it shows and what the person writes', async ({ page }) => {
  const said: Schemas['TimelineEntry'] = { ...handoff, kind: 'message', text: 'Which file?' };
  const list = { actions: [polish, close], review_commit: 'a'.repeat(40) };
  await answer(page, { pages: [page1('idle', [said])], actions: { 'W-1': list } });
  await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');
  const review = (await openReview(page)).getByRole('textbox', { name: 'Text' });
  await review.fill('Greet them by name.');
  await leaveReview(page);
  await (await openText(page, 'polish')).fill('Mention the licence.');
  const fails = (path: string) =>
    page.route(path, (route) =>
      route.fulfill({ status: 500, json: { error: 'Omnigrex could not read this.' } satisfies Schemas['Error'] }),
    );
  await fails('**/api/work-items/W-1');
  await fails('**/api/work-items/W-1/actions');
  await page.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  const outOfDate = page.getByRole('alert').filter({ hasText: 'The page may be out of date' });
  await expect(outOfDate).toBeVisible();
  const unknown = page.getByRole('heading', { name: 'What you can do now is not known' });
  await expect(unknown).toHaveCount(0);

  await page.unroute('**/api/work-items/W-1');
  await outOfDate.getByRole('button', { name: 'Try again' }).click();
  await expect(unknown).toBeVisible();
  await expect(outOfDate).toHaveCount(0);
  await expect(page.getByText('Which file?')).toBeVisible();
  await expect(page.getByRole('textbox', { name: /polish/ })).toHaveValue('Mention the licence.');
  await openReview(page);
  await expect(review).toHaveValue('Greet them by name.');
});

test('what an agent declared does not look like the answer to a write', async ({ page }) => {
  const by = { ...handoff, author: { kind: 'agent', name: 'Developer' } } as const;
  const declared = (['outcome', 'stage_output'] as const).map((kind) => ({
    ...by,
    kind,
    // Each of a Stage of its own, since all that a run declared is one entry.
    stage: kind,
    outcome: 'done',
  }));
  const said = { ...by, kind: 'message' } as const;
  await answer(page, { pages: [page1('idle', [...declared, said])] });
  await page.goto('/work-items/W-1');
  const entries = page.getByRole('article');
  await expect(entries).toHaveCount(3);
  const edges = await entries.evaluateAll((all) =>
    all.map((entry) => {
      const { borderInlineStart, padding } = getComputedStyle(entry);
      return { borderInlineStart, padding };
    }),
  );
  expect(edges[0]).toEqual(edges[1]);
  expect(edges[0]).toEqual(edges[2]);
});

test('the page says that it loads what a person can do', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  let go = () => {};
  const waits = new Promise<void>((resolve) => {
    go = resolve;
  });
  await page.route('**/api/work-items/W-1/actions', async (route) => {
    await waits;
    await route.fallback();
  });
  await page.goto('/work-items/W-1');
  const actions = page.locator('#actions');
  await expect(actions.getByRole('status')).toHaveText('Loading what you can do…');
  go();
  await expect(actions.getByRole('button', { name: 'polish', exact: true })).toBeEnabled();
  await expect(actions.getByRole('status')).toHaveCount(0);
});

test('a note that no agent would get stays and is not sent', async ({ page }) => {
  await answer(page, { pages: [page1('human_handoff', [handoff])], actions: { 'W-1': { actions: [resume, close] } } });
  const writes = await answerWrites(page, accepted, accepted);
  await page.goto('/work-items/W-1');
  const note = page.getByRole('textbox', { name: /note/i });
  await note.fill('Call it welcome.txt.');
  const later = { ...resume, key: 'resume-2' };
  await answer(page, { pages: [page1('dormant', [handoff])], actions: { 'W-1': { actions: [later] } } });
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(page.getByText('Resume takes no text now, so this one is not sent.')).toBeVisible();
  await page.getByRole('button', { name: 'Resume' }).click();
  await expect.poll(() => writes.map(({ body }) => body)).toEqual([null, {}]);
  await expect(page.getByRole('status')).toContainText('Done');
  await expect(note).toHaveValue('Call it welcome.txt.');
});

test('the outcome of a Review stays when there is nothing to review any more', async ({ page }) => {
  const why = 'the Code Host cannot be reached now, so nobody can tell which commit a Review judges. Try again later.';
  for (const after of [{ actions: [close] }, { actions: [close], review_unavailable: why }]) {
    await answer(page, {
      pages: [page1('idle')],
      actions: { 'W-1': { actions: [close], review_commit: 'a'.repeat(40) } },
    });
    await answerWrites(page, accepted);
    await page.goto('/work-items/W-1');
    await (await openReview(page)).getByRole('radio', { name: 'Approve' }).check();
    await answer(page, { pages: [page1('running')], actions: { 'W-1': after } });
    await page.getByRole('button', { name: 'Submit the Review' }).click();
    await expect(page.getByRole('button', { name: 'Submit the Review' })).toHaveCount(0);
    await expect(page.getByRole('status')).toHaveText('Done, by Ann Nowak.');
  }
});

test('a Review that a person began is of the commit that they saw, also while nobody can tell the commit', async ({
  page,
}) => {
  const began = 'a'.repeat(40);
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [close], review_commit: began } } });
  const writes = await answerWrites(page, accepted, accepted);
  await page.goto('/work-items/W-1');
  await (await openReview(page)).getByRole('radio', { name: 'Approve' }).check();
  await leaveReview(page);
  const unknown = { actions: [reopen], review_unavailable: 'the Code Host cannot be reached now. Try again later.' };
  await answer(page, { pages: [page1('closed')], actions: { 'W-1': unknown } });
  await page.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Reopen' })).toBeVisible();
  await expect((await openReview(page)).getByText(unknown.review_unavailable)).toBeVisible();
  await page.getByRole('button', { name: 'Submit the Review' }).click();
  await expect.poll(() => writes[1]?.body).toMatchObject({ verdict: 'approved', commit: began });
});

test('an action tells what it starts, and which Stage it waits for', async ({ page }) => {
  const offered = { actions: [{ ...resume, stage: 'development' }, polish] };
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': offered } });
  await answerWrites(page, { ...accepted, waits_for: 'planning' });
  await page.goto('/work-items/W-1');
  await expect(page.getByRole('button', { name: 'Resume' })).toHaveAccessibleDescription(
    'Starts a new Attempt at the Stage development.',
  );
  await openText(page, 'polish');
  await page.getByRole('button', { name: 'polish', exact: true }).click();
  await expect(page.getByRole('status')).toHaveText(
    'Done, by Ann Nowak. The Stage planning has not ended yet, so this starts after it, unless the work ends or stops first. The timeline tells when something that waited did not start. Then do it again if the page offers it, or resume the work.',
  );
  await answerWrites(page, { ...accepted, waits_for: 'planning', dropped_on_new_commit: true });
  await openText(page, 'polish');
  await page.getByRole('button', { name: 'polish', exact: true }).click();
  await expect(page.getByRole('status')).toContainText(
    'unless the work ends or stops first or the Change Proposal has a new commit by then. The timeline tells',
  );
});

test('an action that would stop running work says so before the click, and stays possible', async ({ page }) => {
  const warning = 'the Stage `polish` used up its runs in this Attempt, so this moves the work to Human Handoff.';
  await answer(page, { pages: [page1('running')], actions: { 'W-1': { actions: [{ ...polish, warning }] } } });
  await page.goto('/work-items/W-1');
  const button = page.getByRole('button', { name: 'polish', exact: true });
  await expect(button).toBeEnabled();
  await expect(button).toHaveAccessibleDescription(
    'the Stage polish used up its runs in this Attempt, so this moves the work to Human Handoff.',
  );
  await expect(page.locator(warningSign)).toHaveCount(1);
});

test('an action that has to wait says how it is lost before the click, which is no warning', async ({ page }) => {
  const note = 'the Stage `polish` starts once the Stage `fix` has ended, unless the work ends or stops first.';
  await answer(page, { pages: [page1('running')], actions: { 'W-1': { actions: [{ ...polish, note }] } } });
  await page.goto('/work-items/W-1');
  await expect(page.getByRole('button', { name: 'polish', exact: true })).toHaveAccessibleDescription(
    note.replaceAll('`', ''),
  );
  await expect(page.locator(warningSign)).toHaveCount(0);
  await expect(page.getByText('Then do it again if the page offers it, or resume the work.')).toHaveCount(1);
});

test('a Review says before it is sent what each verdict starts', async ({ page }) => {
  const nothing = 'no Stage of the Workflow `delivery` starts for a Review that approves.';
  const list: Schemas['ActionList'] = {
    actions: [close],
    review_commit: 'a'.repeat(40),
    review_starts: [
      { verdict: 'approved', reason: nothing },
      { verdict: 'changes_requested', stage: 'respond' },
      { verdict: 'commented', reason: 'no Stage of the Workflow `delivery` starts for a Review that only comments.' },
    ],
  };
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': list } });
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  const verdict = (name: string) => form.getByRole('radio', { name, exact: true });
  await expect(verdict('Approve')).toHaveAccessibleDescription('Starts nothing now.');
  await expect(verdict('Request changes')).toHaveAccessibleDescription('Starts the Stage respond.');
  await expect(verdict('Only comment')).toHaveAccessibleDescription('Starts nothing now.');
  const why = form.getByText('An agent that runs later reads the Review.');
  await expect(why).toHaveCount(0);
  await verdict('Approve').check();
  await expect(why).toContainText('no Stage of the Workflow delivery starts for a Review that approves.');
  await verdict('Request changes').check();
  await expect(why).toHaveCount(0);
});

test('a Review says before it is sent when its verdict stops the work, or may start nothing after all', async ({
  page,
}) => {
  const stops = 'the Stage `respond` used up its runs in this Attempt, so this moves the work to Human Handoff.';
  const waits =
    'the Stage `respond` starts once the Stage `fix` has ended, unless the work ends or stops first or the Change Proposal has a new commit by then.';
  const list: Schemas['ActionList'] = {
    actions: [close],
    review_commit: 'a'.repeat(40),
    review_starts: [
      { verdict: 'approved', warning: stops, note: waits },
      { verdict: 'changes_requested', stage: 'respond', note: waits },
    ],
  };
  await answer(page, { pages: [page1('running')], actions: { 'W-1': list } });
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  for (const [name, told] of [
    ['Approve', `${stops} ${waits}`],
    ['Request changes', waits],
  ] as const) {
    const verdict = form.getByRole('radio', { name });
    await verdict.check();
    await expect(verdict).toHaveAccessibleDescription(told.replaceAll('`', ''));
  }
  await expect(form.locator(warningSign)).toHaveCount(1);
  await expect(form.getByText('Then do it again if the page offers it')).toHaveCount(1);
  await expect(form).not.toContainText(/Starts nothing now|An agent that runs later/);
});

test('after the merge a Review says that nobody reads it, and nothing of reopening', async ({ page }) => {
  const unread =
    'the Change Proposal of the Work Item was merged, so no agent would read this. Further work needs a new Work Item.';
  const list: Schemas['ActionList'] = { actions: [close], review_commit: 'a'.repeat(40) };
  const merged: Schemas['ActionList'] = {
    ...list,
    review_unread: unread,
    review_starts: [
      { verdict: 'approved', stage: 'publish' },
      { verdict: 'commented', reason: 'no Stage starts for it.' },
    ],
  };
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': list } });
  await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  await form.getByRole('textbox', { name: 'Text' }).fill('Greet them by name.');
  await form.getByRole('radio', { name: 'Approve' }).check();
  await leaveReview(page);
  await answer(page, { pages: [page1('closed')], actions: { 'W-1': { ...merged, actions: [reopen] } } });
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(page.getByRole('button', { name: 'Reopen' })).toBeVisible();
  await openReview(page);
  await expect(form.getByText('Further work needs a new Work Item.')).toHaveCount(1);
  await expect(form.getByRole('radio', { name: 'Approve' })).toHaveAccessibleDescription('Starts the Stage publish.');
  await form.getByRole('radio', { name: 'Only comment' }).check();
  await expect(form).not.toContainText(/An agent that runs later|until it is reopened/);
});

test('the merge is told once for all actions that it hinders, and each button refers to it', async ({ page }) => {
  const reason =
    'the Change Proposal of the Work Item was merged, so no agent works on it again. Further work needs a new Work Item.';
  const actions: Schemas['Action'][] = [
    { ...polish, admissible: false, reason, merged: true },
    { ...polish, name: 'check', admissible: false, reason, merged: true },
    { ...polish, name: 'publish' },
    { ...polish, name: 'merge', admissible: false, reason: 'the Work Item has no Change Proposal.' },
    close,
  ];
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions } } });
  await page.goto('/work-items/W-1');
  // What is still possible stands in the panel, and the rest in the side column.
  const section = page.getByRole('main');
  await expect(section.getByText('The Change Proposal was merged')).toHaveCount(1);
  await expect(section).not.toContainText('no agent works on it again');
  for (const name of ['polish', 'check']) {
    const button = section.getByRole('button', { name, exact: true });
    await expect(button).toBeDisabled();
    await expect(button).toHaveAccessibleDescription(/The Change Proposal was merged/);
  }
  await expect(section.getByRole('button', { name: 'publish', exact: true })).toBeEnabled();
  await expect(section.getByRole('button', { name: 'publish', exact: true })).not.toHaveAccessibleDescription(
    /was merged/,
  );
  await expect(section.getByRole('button', { name: 'merge' })).toHaveAccessibleDescription(
    /the Work Item has no Change Proposal\.$/,
  );
});

test('after the merge nothing that waits is said to start behind a question, or to be resumed', async ({ page }) => {
  const [note, commit] = ['the Stage `polish` would wait for the Stage `fix`.', 'a'.repeat(40)];
  const list: Schemas['ActionList'] = {
    actions: [{ ...polish, note }],
    review_commit: commit,
    review_starts: [{ verdict: 'approved', stage: 'polish', note }],
  };
  const main = page.getByRole('main');
  for (const [state, says] of [
    ['waiting_for_input', 'This waits for the Stage fix, which waits for an answer, and after the merge no answer'],
    ['running', 'The Stage fix has not ended yet, so this starts after it'],
  ] as const) {
    const { work_item, ...rest } = page1(state);
    const merged = { ...rest, work_item: { ...work_item, merged: true } };
    await answer(page, { pages: [merged], actions: { 'W-1': list } });
    await answerWrites(page, { ...accepted, waits_for: 'fix' }, { ...accepted, waits_for: 'fix' });
    await page.goto('/work-items/W-1');
    await openText(page, 'polish');
    await page.getByRole('button', { name: 'polish', exact: true }).click();
    await expect(page.getByRole('status')).toContainText(says);
    await (await openReview(page)).getByRole('radio', { name: 'Approve' }).check();
    await page.getByRole('button', { name: 'Submit the Review' }).click();
    await expect(page.getByRole('status').filter({ hasText: says })).toHaveCount(2);
    await expect(main).toContainText('Then do it again if the page offers it.');
    await expect(main).not.toContainText('resume the work');
  }
});

test('an action that goes after the merge says that it is not offered, and not the merge', async ({ page }) => {
  const shows = (...actions: Schemas['Action'][]) =>
    answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [...actions, close] } } });
  const readAgain = async () => {
    await page.getByRole('button', { name: 'Close' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  };
  const optional = { ...polish, input: 'optional' as const };
  await shows(optional);
  await answerWrites(page, accepted, accepted);
  await page.goto('/work-items/W-1');
  const [text, button] = [await openText(page, 'polish'), page.getByRole('button', { name: 'polish', exact: true })];
  await text.fill('Greet them.');
  await shows({ ...optional, admissible: false, reason: 'the Change Proposal was merged.', merged: true });
  await readAgain();
  await expect(button).toHaveAccessibleDescription(/the Change Proposal was merged/i);
  await text.fill('Greet them by name.');
  await shows();
  await readAgain();
  await expect(button).toHaveAccessibleDescription(/this action is not offered now\.$/);
});

test('a closed Work Item offers no Review, and one that a person began says that it is closed', async ({ page }) => {
  const list = { actions: [close], review_commit: 'a'.repeat(40) };
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': list } });
  await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');
  const form = await openReview(page);
  const text = form.getByRole('textbox', { name: 'Text' });
  await text.fill('Greet them by name.');
  await expect(form).not.toContainText('closed');
  await leaveReview(page);
  await answer(page, { pages: [page1('closed')], actions: { 'W-1': { ...list, actions: [reopen] } } });
  await page.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Reopen' })).toBeVisible();
  await openReview(page);
  await expect(form).toContainText('The Work Item is closed, so no agent works on this Review until it is reopened.');
  await expect(text).toHaveValue('Greet them by name.');

  for (const possible of [list, { actions: [], review_unavailable: 'the Code Host cannot be reached now.' }]) {
    await answer(page, { pages: [page1('closed')], actions: { 'W-1': { ...possible, actions: [reopen] } } });
    await page.reload();
    await expect(page.getByRole('button', { name: 'Reopen' })).toBeEnabled();
    await expect(page.getByRole('button', { name: 'Give a Review' })).toHaveCount(0);
  }
});

test('a Review needs a verdict, and Remove takes one comment away', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [], review_commit: 'a'.repeat(40) } } });
  const writes = await answerWrites(page, accepted);
  await page.goto('/work-items/W-1');
  await openReview(page);
  const comments = page.getByRole('group', { name: 'On a line of the new file' });
  for (const [index, file] of ['a.md', 'b.md', 'c.md'].entries()) {
    await page.getByRole('button', { name: 'Add a comment on a line' }).click();
    await comments.nth(index).getByRole('textbox', { name: 'File' }).fill(file);
    await comments.nth(index).getByLabel('Line').fill('3');
    await comments.nth(index).getByRole('textbox', { name: 'Comment' }).fill(`About ${file}`);
  }
  await comments.nth(1).getByRole('button', { name: 'Remove' }).click();
  await expect(comments).toHaveCount(2);

  // The browser goes to what is missing and says so.
  const [submit, verdict] = [page.getByRole('button', { name: 'Submit the Review' }), page.getByRole('radio').first()];
  await submit.click();
  await expect(verdict).toBeFocused();
  expect(await verdict.evaluate((radio: HTMLInputElement) => radio.validationMessage)).not.toBe('');
  expect(writes).toEqual([]);
  await page.getByRole('radio', { name: 'Only comment' }).check();
  await submit.click();
  await expect
    .poll(() => writes[0]?.body)
    .toMatchObject({
      comments: [
        { path: 'a.md', text: 'About a.md' },
        { path: 'c.md', text: 'About c.md' },
      ],
    });
});

test('on a phone the outcome comes into view', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  const actions = Array.from({ length: 12 }, (_, index) => ({ ...polish, name: `polish-${index}`, key: `${index}` }));
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions } } });
  await answerWrites(page, { accepted: false, reason: 'the work is active.' });
  await page.goto('/work-items/W-1');
  await page.getByRole('button', { name: 'polish-11', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('the work is active.');
  await expect(page.getByRole('alert')).toBeInViewport();
});
