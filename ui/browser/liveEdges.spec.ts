import type { Page } from '@playwright/test';
import { answer, decides, expect, expectTables, type Schemas } from './api';
import { readsOf, test } from './events';
import { openReview, openText } from './forms';

// What the page does when the event stream or a read does not work (M9 slice U6), and what an update leaves alone, beyond
// live.spec.ts.

const at = '2026-12-20T09:00:00Z';
const greeting: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'running',
  active_stage: 'develop',
};
const pageOf = (item: Schemas['WorkItem'], timeline: Schemas['TimelineEntry'][] = []): Schemas['WorkItemPage'] => ({
  work_item: item,
  timeline,
  plan_revisions: [],
});

for (const { what, answered } of [
  { what: 'a refusal with 401', answered: { status: 401, json: { error: 'No.' } satisfies Schemas['Error'] } },
  { what: 'a refusal with 403', answered: { status: 403, json: { error: 'No.' } satisfies Schemas['Error'] } },
  { what: 'the sign-in page', answered: { status: 200, contentType: 'text/html', body: '<h1>Sign in</h1>' } },
]) {
  test(`${what} in place of the stream causes few requests, and alarms nobody`, async ({ page }) => {
    await page.clock.install();
    await answer(page, { pages: [pageOf(greeting)] });
    let asked = 0;
    await page.route('**/api/events', (route) => {
      asked++;
      return route.fulfill(answered);
    });
    const reads = readsOf(page);
    await page.goto('/work-items/W-3');
    await expect(page.getByRole('main')).toContainText('Add a farewell');
    await reads.forget();
    const before = asked;
    expect(before).toBeLessThanOrEqual(6);
    await reads.passes(60_000);
    expect(asked).toBeGreaterThan(before + 1);
    // The pauses grow, from about a second to about a minute.
    expect(asked).toBeLessThanOrEqual(8);
    expect(reads.all()).toEqual([]);
    await expect(page.getByRole('alert')).toHaveCount(0);
  });
}

for (const path of ['/', '/usage', '/work-items/W-3']) {
  test(`a page that is not current for long says so quietly, until it is, on ${path}`, async ({ page, events }) => {
    events.answers('with an error');
    const usage = used(100);
    await answer(page, {
      workItems: [greeting],
      pages: [pageOf(greeting)],
      usage: [{ repository: 'acme/widgets', usage, work_items: [{ reference: 'W-3', title: greeting.title, usage }] }],
    });
    await page.goto(path);
    await expect(page.getByRole('main')).toContainText('Add a farewell');
    const behind = page.getByText('This page does not update by itself now.');
    await page.clock.runFor(20_000);
    await expect(behind).toHaveCount(0);
    await page.clock.runFor(15_000);
    await expect(behind).toBeVisible();
    await expect(page.getByText('It catches up once Omnigrex answers again.')).toBeVisible();
    await expect(page.getByRole('alert')).toHaveCount(0);
    events.answers('at once');
    await page.clock.runFor(60_000);
    await expect(behind).toHaveCount(0);
  });
}

test('a connection that died without a word is replaced', async ({ page, events }) => {
  await answer(page, { workItems: [greeting] });
  const reads = readsOf(page);
  await page.goto('/');
  await expect.poll(events.open).toBe(1);
  await reads.passes(35_000);
  expect(events.asked()).toBe(1);
  // Omnigrex sends a line at least every 15 seconds, so nothing in 40 seconds is no quiet time.
  await page.clock.runFor(10_000);
  await expect.poll(events.asked).toBe(2);
  await expect.poll(events.open).toBe(1);
});

test('what an agent did last is not shown while nobody tells what it does', async ({ page, events }) => {
  events.runs({ work_item: 'W-3', stage: 'develop', tool: { name: 'bash', status: 'running' } });
  await answer(page, { workItems: [greeting] });
  await page.goto('/');
  const activity = page.getByRole('row').getByText('bash running');
  await expect(activity).toBeVisible();
  // It changes with every step, so nobody who hears the page is told each.
  const live = '[aria-live], [role=status], [role=alert], [role=log], output';
  expect(await activity.evaluate((shown, live) => shown.closest(live) !== null, live)).toBe(false);
  events.answers('with an error');
  events.breakOff();
  await expect(activity).toHaveCount(0);
  await expect(page.getByRole('row', { name: 'W-3' })).toBeVisible();
});

test('an update that fails leaves what there is, and comes later', async ({ page, events }) => {
  await answer(page, { inbox: [{ work_item: greeting, needed: [] }] });
  const reads = readsOf(page);
  await page.goto('/');
  await expect(page.getByText('Add a farewell')).toBeVisible();
  await expect.poll(events.open).toBe(1);
  let failed = 0;
  await page.route('**/api/inbox*', (route) => {
    failed++;
    return route.fulfill({ status: 500, json: { error: 'Omnigrex could not read the inbox.' } });
  });
  await events.changed('W-3');
  await expect.poll(() => failed).toBeGreaterThan(0);
  await reads.passes(1500);
  expect(failed).toBeLessThanOrEqual(4);
  await expect(page.getByText('Add a farewell')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await answer(page, { inbox: [{ work_item: { ...greeting, title: 'Add a goodbye' }, needed: [] }] });
  await reads.passes(15_000);
  await expect(page.getByText('Add a goodbye')).toBeVisible();
  // The page began its stream again after each read that failed, and left none open.
  await expect.poll(events.open).toBe(1);
});

test('a tab that is shown again without a stream reads once', async ({ page, events }) => {
  await answer(page, { workItems: [greeting] });
  const reads = readsOf(page);
  await page.goto('/');
  await expect.poll(events.open).toBe(1);
  await reads.forget();
  await showTab(page, 'hidden');
  await expect.poll(events.open).toBe(0);
  events.answers('later');
  await answer(page, { workItems: [{ ...greeting, title: 'Add a goodbye' }] });
  await showTab(page, 'visible');
  await expect(page.getByRole('row', { name: 'W-3' })).toContainText('Add a goodbye');
  expect(reads.of('/api/work-items')).toBe(1);
});

const showTab = (page: Page, state: 'hidden' | 'visible') =>
  page.evaluate((now) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => now });
    document.dispatchEvent(new Event('visibilitychange'));
  }, state);

for (const { what, path, prepare, button } of [
  {
    what: 'a declared action',
    path: 'actions/polish',
    button: 'polish',
    prepare: (page: Page) => openText(page, 'polish'),
  },
  { what: 'a resume', path: 'resume', button: 'Resume' },
  { what: 'closing', path: 'close', button: 'Close' },
  { what: 'reopening', path: 'reopen', button: 'Reopen' },
  {
    what: 'a start',
    path: 'start',
    button: 'Start',
    prepare: (page: Page) => page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery'),
  },
  { what: 'a creation of a Ticket', path: 'mirror', button: 'Create a new Ticket' },
  {
    what: 'a link to a Ticket',
    path: 'mirror/link',
    button: 'Link this Ticket',
    prepare: (page: Page) => page.getByLabel('Ticket number').fill('7'),
  },
] as { what: string; path: string; button: string; prepare?: (page: Page) => Promise<unknown> }[]) {
  test(`${what} whose answer was lost is not done twice after the page updated`, async ({ page, events }) => {
    // Each of them is possible again, as after the first one was done and what it caused ended.
    const shows = (round: number) => {
      const actions = [
        { kind: 'declared' as const, name: 'polish', input: 'optional' as const },
        { kind: 'resume' as const },
        { kind: 'close' as const },
        { kind: 'reopen' as const },
      ].map((action) => ({ ...action, admissible: true, key: `key-${round}` }));
      const shown = { ...greeting, state: 'human_handoff' as const, title: `Round ${round}`, active_stage: `${round}` };
      return answer(page, {
        pages: [{ ...pageOf(shown, [{ kind: 'human_handoff', at }]), mirror: { kind: 'Ticket', key: `key-${round}` } }],
        actions: { 'W-3': { actions } },
        starts: { 'W-3': [{ name: 'delivery', admissible: true, key: `key-${round}` }] },
      });
    };
    await shows(1);
    const by: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
    const writes = await decides(page, `W-3/${path}`, (write) => {
      if (write === 1) {
        return 'lost';
      }
      return write === 2 ? { accepted: true, by, repeated: 'by_you' } : { accepted: true, by };
    });
    const reads = readsOf(page);
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    const act = page.getByRole('button', { name: button, exact: true });
    await prepare?.(page);
    await reads.forget();
    await act.click();
    await expect(page.getByText('Omnigrex did not answer.')).toBeVisible();

    await shows(2);
    await events.changed('W-3');
    await expect(page.getByRole('heading', { level: 1 })).toContainText('Round 2');
    await expect.poll(() => reads.of('/api/work-items/W-3/actions')).toBe(1);
    await expect.poll(() => reads.of('/api/work-items/W-3/workflows')).toBe(1);
    await reads.passes(300);
    await act.click();
    await expect(page.getByRole('status')).toContainText('You did this before');
    expect(writes.map(({ key }) => key)).toEqual(['key-1', 'key-1']);
    // Now the person knows of the first one, and wants another one.
    await act.click();
    await expect.poll(() => writes.map(({ key }) => key)).toEqual(['key-1', 'key-1', 'key-2']);
  });
}

test('an unanswered action keeps its key also when another one is done meanwhile', async ({ page }) => {
  const action = (name: string): Schemas['Action'] => ({ kind: 'declared', name, admissible: true, key: `${name}-1` });
  await answer(page, {
    pages: [pageOf(greeting)],
    actions: { 'W-3': { actions: [action('polish'), action('test')] } },
  });
  const by: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
  const polishes = await decides(page, 'W-3/actions/polish', (write) =>
    write === 1 ? 'lost' : { accepted: true, by, repeated: 'by_you' },
  );
  await decides(page, 'W-3/actions/test', async () => {
    const next = { ...action('polish'), key: 'polish-2' };
    await answer(page, { pages: [pageOf(greeting)], actions: { 'W-3': { actions: [next] } } });
    return { accepted: true, by };
  });
  await page.goto('/work-items/W-3');
  await page.getByRole('button', { name: 'polish' }).click();
  await expect(page.getByText('Omnigrex did not answer.')).toBeVisible();
  await page.getByRole('button', { name: 'test' }).click();
  await expect(page.getByRole('button', { name: 'test' })).toHaveCount(0);
  await page.getByRole('button', { name: 'polish' }).click();
  await expect(page.getByRole('status')).toContainText('You did this before');
  expect(polishes.map(({ key }) => key)).toEqual(['polish-1', 'polish-1']);
});

const [first, second, third] = ['a', 'b', 'c'].map((digit) => digit.repeat(40)) as [string, string, string];
const showsCommit = (page: Page, commit: string | undefined, stage: string) =>
  answer(page, {
    pages: [pageOf({ ...greeting, active_stage: stage })],
    actions: { 'W-3': { actions: [], review_commit: commit } },
  });
const byAnn: Schemas['ActionResult'] = { accepted: true, by: { kind: 'user', name: 'Ann Nowak' } };
const commitsOf = (writes: { body: unknown }[]) =>
  writes.map(({ body }) => (body as Schemas['ReviewSubmission']).commit);

test('a Review stays of the commit that the person saw until they send it of another', async ({ page, events }) => {
  await showsCommit(page, first, 'develop');
  const refusal = 'the Change Proposal is at another commit by now than the one that you reviewed.';
  const writes = await decides(page, 'W-3/reviews', (write) => {
    if (write === 1) {
      return { accepted: false, reason: refusal };
    }
    return write === 2 ? 'lost' : byAnn;
  });
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  const form = await openReview(page);
  await form.getByRole('radio', { name: 'Approve' }).check();
  await form.getByRole('button', { name: /Add a comment/ }).click();
  await form.getByRole('textbox', { name: 'File' }).fill('docs/greeting.md');
  await form.getByLabel('Line').fill('12');
  await form.getByRole('textbox', { name: 'Comment' }).fill('Say this in one sentence.');
  const submit = form.getByRole('button', { name: 'Submit the Review', exact: true });

  await showsCommit(page, second, 'review');
  await events.changed('W-3');
  await expect(form).toContainText('Of the commit aaaaaaaaaaaa, the one that you saw.');
  await expect(form).toContainText('at bbbbbbbbbbbb, which is newer than aaaaaaaaaaaa');
  await submit.click();
  await expect(page.getByRole('alert')).toContainText(refusal);
  await expect(form).toContainText('at bbbbbbbbbbbb, which is newer than aaaaaaaaaaaa');
  await expect(form.getByRole('textbox', { name: 'Comment' })).toHaveValue('Say this in one sentence.');
  await expect(submit).toHaveCount(0);
  await form.getByRole('button', { name: 'Submit the Review of bbbbbbbbbbbb' }).click();
  await expect(page.getByText('Omnigrex did not answer.')).toBeVisible();

  // It is of the one that they chose, also when its answer was lost.
  await showsCommit(page, third, 'polish');
  await events.changed('W-3');
  await expect(form).toContainText('at cccccccccccc, which is newer than bbbbbbbbbbbb');
  await submit.click();
  await expect(page.getByRole('status')).toContainText('Done, by Ann Nowak.');
  expect(commitsOf(writes)).toEqual([first, second, second]);
  expect(writes[2]?.key).toBe(writes[1]?.key);
});

for (const { when, knows } of [
  { when: 'before the refusal', knows: true },
  { when: 'between the refusal and the reading', knows: false },
]) {
  test(`a Review that is refused for something else takes no commit that came ${when}`, async ({ page, events }) => {
    await showsCommit(page, first, 'develop');
    const refusal = 'a Review that does not approve needs a text or a comment.';
    const writes = await decides(page, 'W-3/reviews', async (write) => {
      if (write > 1) {
        return byAnn;
      }
      await showsCommit(page, second, 'review');
      return { accepted: false, reason: refusal };
    });
    const reads = readsOf(page);
    await page.goto('/work-items/W-3');
    await expect.poll(events.open).toBe(1);
    const form = await openReview(page);
    await form.getByRole('radio', { name: 'Request changes' }).check();
    if (knows) {
      await showsCommit(page, second, 'review');
      await events.changed('W-3');
      await expect(form).toContainText('at bbbbbbbbbbbb');
    }
    // A screen reader tells what comes into a region that is there already.
    const told = form.locator('[aria-live=polite]');
    await expect(told).toHaveCount(1);
    await expect(told).toBeEmpty();
    await form.getByRole('button', { name: 'Submit the Review', exact: true }).click();
    await expect(page.getByRole('alert')).toContainText(refusal);
    await expect(told).toContainText('The Change Proposal is at bbbbbbbbbbbb');
    const offered = form.getByRole('button', { name: 'Submit the Review of bbbbbbbbbbbb' });
    await expect(offered).toBeVisible();
    await expect(form).toContainText('Of the commit aaaaaaaaaaaa, the one that you saw.');
    await expect(form).toContainText('at bbbbbbbbbbbb, which is newer than aaaaaaaaaaaa');

    // What comes while the person looks at the new commit does not take its place.
    await showsCommit(page, third, 'polish');
    await events.changed('W-3');
    await expect(page.getByRole('main')).toContainText('polish');
    await reads.passes(500);
    await form.getByRole('textbox', { name: 'Text' }).fill('Greet them by name.');
    // A double click is one Review, after which the form is empty.
    await offered.evaluate((button: HTMLElement) => {
      button.click();
      button.click();
    });
    await expect(page.getByRole('status')).toContainText('Done, by Ann Nowak.');
    await expect(form).toHaveCount(0);
    await openReview(page);
    await expect(form.getByRole('textbox', { name: 'Text' })).toHaveValue('');
    expect(commitsOf(writes)).toEqual([first, second]);
  });
}

test('a Review that is accepted leaves the form, also when the page learns of a new commit meanwhile', async ({
  page,
}) => {
  await showsCommit(page, first, 'develop');
  const read = Promise.withResolvers<void>();
  const accepted = Promise.withResolvers<void>();
  const writes = await decides(page, 'W-3/reviews', async (write) => {
    if (write > 1) {
      await accepted.promise;
      return byAnn;
    }
    await showsCommit(page, second, 'develop');
    await page.route('**/api/work-items/W-3/actions', async (route) => {
      await read.promise;
      await route.fallback();
    });
    return { accepted: false, reason: 'Omnigrex is busy.' };
  });
  await page.goto('/work-items/W-3');
  const form = await openReview(page);
  await form.getByRole('radio', { name: 'Approve' }).check();
  await form.getByRole('textbox', { name: 'Text' }).fill('Well done.');
  const submit = form.getByRole('button', { name: 'Submit the Review', exact: true });
  await submit.click();
  await expect(page.getByRole('alert')).toContainText('Omnigrex is busy.');
  await submit.click();
  await expect.poll(() => writes.length).toBe(2);
  read.resolve();
  await expect(form).toContainText('at bbbbbbbbbbbb, which is newer than aaaaaaaaaaaa');
  accepted.resolve();
  await expect(page.getByRole('status')).toContainText('Done, by Ann Nowak.');
  await expect(form).toHaveCount(0);
  await openReview(page);
  await expect(form.getByRole('textbox', { name: 'Text' })).toHaveValue('');
  await expect(form.getByRole('radio', { name: 'Approve' })).not.toBeChecked();
});

test('a Review is offered for no other commit while nobody can tell the commit', async ({ page, events }) => {
  await showsCommit(page, first, 'develop');
  const unknown = { actions: [], review_unavailable: 'the Code Host cannot be reached now. Try again later.' };
  await decides(page, 'W-3/reviews', async () => {
    await answer(page, { pages: [pageOf(greeting)], actions: { 'W-3': unknown } });
    return { accepted: false, reason: unknown.review_unavailable };
  });
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  const form = await openReview(page);
  await form.getByRole('radio', { name: 'Approve' }).check();
  await form.getByRole('button', { name: 'Submit the Review' }).click();
  await expect(form).toContainText(unknown.review_unavailable);
  await expect(form.getByRole('button', { name: 'Submit the Review', exact: true })).toBeVisible();

  await showsCommit(page, second, 'review');
  await events.changed('W-3');
  await expect(form.getByRole('button', { name: 'Submit the Review of bbbbbbbbbbbb' })).toBeVisible();
});

test('a Review of a Change Proposal that is gone stands alone only when the person says so', async ({ page }) => {
  await showsCommit(page, first, 'develop');
  const writes = await decides(page, 'W-3/reviews', async (write) => {
    if (write > 1) {
      return byAnn;
    }
    await showsCommit(page, undefined, 'review');
    return { accepted: false, reason: 'the Work Item has no Change Proposal now.' };
  });
  await page.goto('/work-items/W-3');
  const form = await openReview(page);
  await form.getByRole('radio', { name: 'Approve' }).check();
  await form.getByRole('button', { name: 'Submit the Review', exact: true }).click();
  await expect(form).toContainText('There is no Change Proposal now.');
  await form.getByRole('button', { name: 'Submit the Review without a commit' }).click();
  await expect(page.getByRole('status')).toContainText('Done, by Ann Nowak.');
  expect(commitsOf(writes)).toEqual([first, undefined]);
});

const actionsPath = '/api/work-items/W-3/actions';
const showsStage = (page: Page, stage: string) =>
  answer(page, {
    pages: [pageOf({ ...greeting, active_stage: stage })],
    actions: { 'W-3': { actions: [{ kind: 'declared', name: `leave ${stage}`, admissible: true, key: stage }] } },
  });

test('a tab that was opened in the background shows what is possible now', async ({ page, events }) => {
  await page.addInitScript(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
  });
  await showsStage(page, 'develop');
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'leave develop' })).toBeVisible();
  await reads.forget();
  // Many tabs would use up the connections of the browser.
  expect(events.asked()).toBe(0);
  // The state and the Stage are the same, but another action is offered.
  await answer(page, {
    pages: [pageOf(greeting)],
    actions: { 'W-3': { actions: [{ kind: 'close', admissible: true, key: 'close:0' }] } },
  });
  await showTab(page, 'visible');
  await expect(page.getByRole('button', { name: 'Close' })).toBeVisible();
  await expect.poll(events.open).toBe(1);
  await reads.passes(1500);
  expect(reads.of(actionsPath)).toBe(1);
});

test('an answer that comes after the tab was hidden asks the Code Host once it is shown', async ({ page, events }) => {
  await showsStage(page, 'develop');
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'leave develop' })).toBeVisible();
  await expect.poll(events.open).toBe(1);
  await reads.forget();

  await showsStage(page, 'review');
  let release = () => {};
  const hidden = new Promise<void>((resolve) => {
    release = resolve;
  });
  await page.route('**/api/work-items/W-3', async (route) => {
    await hidden;
    await route.fallback();
  });
  await events.changed('W-3');
  await expect.poll(() => reads.of('/api/work-items/W-3')).toBe(1);
  // This one makes another read due.
  await events.changed('W-3');
  events.runs({ work_item: 'W-3', stage: 'develop', tool: { name: 'bash', status: 'running' } });
  await expect(page.getByRole('main')).toContainText('bash');
  await page.clock.runFor(1000);
  expect(reads.of('/api/work-items/W-3')).toBe(1);
  await showTab(page, 'hidden');
  release();
  await expect(page.getByRole('main')).toContainText('review');
  await reads.passes(3000);
  expect(reads.of('/api/work-items/W-3')).toBe(1);
  expect(reads.of(actionsPath)).toBe(0);
  await showTab(page, 'visible');
  await expect(page.getByRole('button', { name: 'leave review' })).toBeVisible();
  await reads.passes(1500);
  expect(reads.of(actionsPath)).toBe(1);
  expect(reads.of('/api/work-items/W-3/workflows')).toBe(1);
});

test('the line about a question leads to it', async ({ page }) => {
  const round = (reference: string, open?: boolean): Schemas['TimelineEntry'] => ({
    kind: 'question_round',
    at,
    author: { kind: 'agent', name: 'developer' },
    reference,
    open,
    questions: [{ id: 'q', text: `What about ${reference}?` }],
  });
  await answer(page, {
    pages: [pageOf({ ...greeting, state: 'waiting_for_input' }, [round('R1'), round('R2', true)])],
  });
  await page.goto('/work-items/W-3');
  await page.getByRole('link', { name: 'Answer R2' }).click();
  await expect(page).toHaveURL(/#actions$/);
  await expect(page.locator(':target')).toContainText('What about R2?');
  await expect(page.locator(':target')).toBeInViewport();
});

test('a person writes on when somebody else takes the action away', async ({ page, events }) => {
  const actions: Schemas['Action'][] = [
    { kind: 'declared', name: 'polish', input: 'optional', admissible: true, key: 'polish-1' },
    { kind: 'close', admissible: true, key: 'close-1' },
  ];
  await answer(page, { pages: [pageOf(greeting)], actions: { 'W-3': { actions } } });
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  const text = await openText(page, 'polish');
  await text.fill('Mind the commas.');
  await text.evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(2, 7));
  await answer(page, {
    pages: [pageOf({ ...greeting, state: 'closed', active_stage: undefined })],
    actions: { 'W-3': { actions: [{ kind: 'reopen', admissible: true, key: 'reopen-1' }] } },
  });
  await events.changed('W-3');
  await expect(page.getByRole('button', { name: 'Reopen' })).toBeVisible();
  await expect(text).toBeFocused();
  await expect(text).toHaveValue('Mind the commas.');
  expect(await text.evaluate((field: HTMLTextAreaElement) => [field.selectionStart, field.selectionEnd])).toEqual([
    2, 7,
  ]);
});

test('a person writes on when their field goes from the panel to the side column and back', async ({
  page,
  events,
}) => {
  const polish: Schemas['Action'] = {
    kind: 'declared',
    name: 'polish',
    input: 'optional',
    admissible: true,
    key: 'p-1',
  };
  const shows = (state: Schemas['WorkItem']['state']) =>
    answer(page, { pages: [pageOf({ ...greeting, state })], actions: { 'W-3': { actions: [polish] } } });
  await shows('idle');
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  const text = await openText(page, 'polish');
  await text.fill('Mind the commas.');
  await text.evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(2, 7));
  for (const [state, region] of [
    ['running', 'Actions'],
    ['idle', 'Choose how to go on'],
  ] as const) {
    await shows(state);
    await events.changed('W-3');
    const moved = page.getByRole('region', { name: region }).getByRole('textbox', { name: /polish/ });
    await expect(moved).toHaveValue('Mind the commas.');
    await expect(moved).toBeFocused();
    expect(await moved.evaluate((field: HTMLTextAreaElement) => [field.selectionStart, field.selectionEnd])).toEqual([
      2, 7,
    ]);
  }
});

const used = (input: number): Schemas['Usage'] => {
  const tokens = { input_tokens: input, output_tokens: 1, cache_read_tokens: 0, cache_write_tokens: 0, cost: '0.5' };
  return { ...tokens, models: [{ model: 'openai/gpt-6.1-sol', ...tokens }] };
};
const usageOf = (input: number): Schemas['RepositoryUsage'][] => [
  {
    repository: 'acme/widgets',
    usage: used(input),
    work_items: [{ reference: 'W-3', title: 'Add a farewell', usage: used(input) }],
  },
];

test('the usage follows many calls with one read in 30 seconds, and at once when it is shown again', async ({
  page,
  events,
}) => {
  await answer(page, { usage: usageOf(100) });
  const reads = readsOf(page);
  await page.goto('/usage');
  await page.getByRole('button', { name: 'Show token counts' }).click();
  const row = page.getByRole('row').filter({ hasText: 'W-3' });
  await expect(row).toContainText('100');
  await expect.poll(events.open).toBe(1);
  await page.clock.runFor(31_000);
  await reads.forget();

  for (let second = 1; second <= 60; second++) {
    await answer(page, { usage: usageOf(1000 + second) });
    events.changedAtOnce('W-3');
    await page.clock.runFor(1000);
  }
  await page.clock.runFor(31_000);
  // The last call is there, too.
  await expect(row).toContainText('1,060');
  expect(reads.of('/api/usage')).toBeGreaterThanOrEqual(2);
  expect(reads.of('/api/usage')).toBeLessThanOrEqual(4);

  await showTab(page, 'hidden');
  await expect.poll(events.open).toBe(0);
  await answer(page, { usage: usageOf(2000) });
  await showTab(page, 'visible');
  await page.clock.runFor(5000);
  await expect(row).toContainText('2,000');
});

test('on a phone what an agent does stands whole in the list of what runs', async ({ page, events }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  events.runs({
    work_item: 'W-3',
    stage: 'develop',
    tool: { name: 'publish_changes', status: 'running' },
    steps_used: 1234,
    step_limit: 2000,
  });
  await answer(page, { workItems: [greeting] });
  await page.goto('/');
  const item = page.getByRole('listitem').filter({ hasText: 'W-3' });
  await expect(item).toContainText('publish_changes running');
  for (const text of ['publish_changes', '1234 of 2000 steps']) {
    await expect(item.getByText(text)).toBeInViewport({ ratio: 1 });
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('on a phone the cost is in the card of the Work Item', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await answer(page, { usage: usageOf(100) });
  await page.goto('/usage');
  await expectTables(page, 'cards');
  await expect(page.getByRole('row').filter({ hasText: 'W-3' }).getByText('$0.50')).toBeInViewport({ ratio: 1 });
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('the activity stays on its lines, and the table within the page', async ({ page, events }) => {
  events.runs({
    work_item: 'W-3',
    stage: 'develop',
    tool: { name: 'bash', status: 'running' },
    steps_used: 17,
    step_limit: 40,
  });
  const title = 'Say goodbye to first-time contributors when their change is merged';
  const proposal = { name: 'Pull Request #11', url: 'https://code.example/11' };
  await answer(page, { workItems: [{ ...greeting, title, change_proposal: proposal }] });
  // The first one is the narrowest window with a table.
  for (const width of [1024, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    for (const text of ['bash running', '17 of 40 steps']) {
      const part = page.getByRole('row').getByText(text);
      await expect(part).toBeVisible();
      expect((await part.boundingBox())?.height).toBeLessThan(30);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  }
});

// Another system has wider fonts, and a person may have larger ones, so nothing may just fit.
test('no page scrolls sideways with a wide font and long names, on either side of where the tables become cards or a list', async ({
  page,
  events,
}) => {
  const tokens = {
    input_tokens: 12_345_678,
    output_tokens: 1_234_567,
    cache_read_tokens: 123_456_789,
    cache_write_tokens: 7,
  };
  const models = [
    { model: 'openai/gpt-6.1-sol', ...tokens, cost: '1234.5' },
    { model: 'local/small', ...tokens },
  ];
  const usage: Schemas['Usage'] = { ...tokens, cost: '1234.5', models };
  const usual: Schemas['WorkItem'] = {
    ...greeting,
    title: 'Say goodbye to first-time contributors when their change is merged',
    change_proposal: { name: 'Pull Request #1234', url: 'https://code.example/1234' },
    ci_outcome: 'timed_out',
    started_at: '2026-01-01T09:00:00Z',
    usage,
  };
  const long = {
    ...usual,
    repository: 'some-organisation/documentation_and_websites',
    workflow: 'delivery-with-planning',
    active_stage: 'thorough_review',
  };
  const runs = (item: Schemas['WorkItem'], tool: string) =>
    events.runs({
      work_item: item.reference,
      stage: item.active_stage ?? '',
      tool: { name: tool, status: 'succeeded' },
      steps_used: 117,
      step_limit: 400,
    });
  const round: Schemas['TimelineEntry'] = {
    kind: 'outcome',
    at,
    stage: 'thorough_review',
    outcome: 'noted',
    text: 'Read.',
  };
  const note =
    'the Stage `thorough_review` starts once the Stage `documentation_and_websites` has ended, unless the work ends or stops first or the Change Proposal has a new commit by then.';
  // Verdana is as wide as the font of many Linux systems, which have it in place of Verdana.
  const wide = (size: string) =>
    page.evaluate((size) => {
      document.body.style.fontFamily = 'Verdana, sans-serif';
      document.documentElement.style.fontSize = size;
    }, size);
  runs(usual, 'bash');
  await answer(page, { workItems: [usual] });
  await page.setViewportSize({ width: 1024, height: 900 });
  await page.goto('/');
  await expect(page.getByText('117 of 400 steps')).toBeVisible();
  // Everything stays in its column.
  await wide('100%');
  const cells = page.getByRole('table').locator('th, td');
  expect(await cells.evaluateAll((all) => all.filter((cell) => cell.scrollWidth > cell.clientWidth).length)).toBe(0);

  runs(long, 'omnigrex_request_clarification');
  await answer(page, {
    workItems: [long],
    inbox: [{ work_item: { ...long, reference: 'W-4', state: 'completed' }, needed: [round] }],
    pages: [{ ...pageOf(long), stage_usage: [{ stage: 'thorough_review', usage }] }],
    actions: {
      'W-3': {
        actions: [{ kind: 'declared', name: 'check', admissible: true, note, key: 'check' }],
        review_commit: 'a'.repeat(40),
        review_starts: [{ verdict: 'changes_requested', stage: 'thorough_review', note }],
      },
    },
    usage: [
      { repository: long.repository, usage, work_items: [{ reference: long.reference, title: long.title, usage }] },
    ],
  });
  for (const { path, tokens = false } of [
    { path: '/' },
    { path: '/usage' },
    { path: '/usage', tokens: true },
    { path: '/work-items/W-3' },
  ]) {
    await page.goto(path);
    await expect(page.getByText(long.repository).filter({ visible: true }).first()).toBeVisible();
    if (path.startsWith('/work-items')) {
      await page.getByRole('region', { name: 'Usage' }).locator('summary').click();
      await openReview(page);
      await expect(page.getByText('starts once the Stage')).toHaveCount(2);
    }
    if (tokens) {
      await page.getByRole('button', { name: 'Show token counts' }).click();
    }
    // With the larger font, the tables begin at 1596. The last one is the font of a person who needs a very large one.
    for (const [width, size = '120%'] of [
      ...[320, 390, 1023, 1024, 1375, 1376, 1440, 1595, 1596, 1800].map((width): [number] => [width]),
      [320, '24px'],
    ] as [number, string?][]) {
      await page.setViewportSize({ width, height: 900 });
      await wide(size);
      if (path === '/') {
        await expect(page.getByRole('table')).toHaveCount(width < 1024 ? 0 : 1);
      } else {
        // The cost alone needs no columns, and the side column of a Work Item is narrow on every screen.
        await expectTables(page, tokens && width >= 1596 ? 'tables' : 'cards');
      }
      const needed = await page.evaluate(() => document.documentElement.scrollWidth);
      expect(needed, `${path} at ${width} with a font of ${size}`).toBeLessThanOrEqual(width);
      // What is too long for its card goes over the edge of that first.
      const over = (tables: Element[]) => tables.filter((table) => table.scrollWidth > table.clientWidth).length;
      expect(await page.locator('main table').evaluateAll(over), `tables that are too narrow at ${width}`).toBe(0);
      // The dialog of the Review would scroll by itself.
      const beyond = (dialog: HTMLElement) => dialog.scrollWidth - dialog.clientWidth;
      for (const dialog of await page.getByRole('dialog').all()) {
        expect(await dialog.evaluate(beyond), `the dialog at ${width}`).toBeLessThanOrEqual(0);
      }
    }
  }
});
