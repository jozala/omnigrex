import type { Page } from '@playwright/test';
import { answer, decides, expect, type Schemas } from './api';
import { readsOf, test } from './events';
import { openText } from './forms';

// M9 slice U6 "Live activity" (UI-Q23, Q36, Q42, Q45; decisions 0039 and 0111; M9 plan section 2.3).
// internal/scenario/configurabletarget/m9_u6_test.go covers what the stream tells, and this what the page makes of it.
// "Within a few seconds" is within the five that an expectation waits.

const at = '2026-12-20T09:00:00Z';
const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const carl: Schemas['Author'] = { kind: 'user', name: 'Carl Berg' };
const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };

const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'running',
  active_stage: 'develop',
};
const docs: Schemas['WorkItem'] = {
  reference: 'W-2',
  title: 'Look at the docs',
  repository: 'acme/gadgets',
  workflow: 'audit',
  state: 'idle',
};
const waits: Schemas['WorkItem'] = { ...farewell, state: 'waiting_for_input' };
const round: Schemas['TimelineEntry'] = {
  kind: 'question_round',
  at,
  author: developer,
  reference: 'R1',
  open: true,
  questions: [
    {
      id: 'q-tone',
      text: 'Which tone?',
      options: [
        { id: 'warm', label: 'Warm' },
        { id: 'plain', label: 'Plain' },
      ],
    },
    { id: 'q-file', text: 'Which file?' },
  ],
};
const said = (text: string): Schemas['TimelineEntry'] => ({ kind: 'message', at, author: carl, text });
const close: Schemas['Action'] = { kind: 'close', admissible: true, key: 'close-1' };
const polish: Schemas['Action'] = {
  kind: 'declared',
  name: 'polish',
  input: 'optional',
  admissible: true,
  key: 'polish-1',
};

const pageOf = (
  work_item: Schemas['WorkItem'],
  timeline: Schemas['TimelineEntry'][] = [],
): Schemas['WorkItemPage'] => ({ work_item, timeline, plan_revisions: [] });

const showsPage = (
  page: Page,
  item: Schemas['WorkItem'],
  timeline: Schemas['TimelineEntry'][] = [],
  actions: Schemas['Action'][] = [close, polish],
) => answer(page, { pages: [pageOf(item, timeline)], actions: { [item.reference]: { actions } } });

/** Answers with W-3, which has title, for its page and for the list of Home that api has, and leaves the other list empty. */
const showsIn = (page: Page, api: string, title: string) => {
  const item = { ...farewell, title };
  return answer(page, {
    workItems: api === '/api/work-items' ? [item] : [],
    inbox: api === '/api/inbox' ? [{ work_item: item, needed: [round] }] : [],
    pages: [pageOf(item)],
  });
};

const works = (more: Partial<Schemas['RunningTurn']> = {}): Schemas['RunningTurn'] => ({
  work_item: 'W-3',
  stage: 'develop',
  ...more,
});

/** Longer than the page waits before it asks for the stream again, after the few failures of a test. */
const longestRetry = 15_000;
const pagePath = '/api/work-items/W-3';
const actionsPath = `${pagePath}/actions`;
const main = (page: Page) => page.getByRole('main');
const row = (page: Page, reference: string) => page.getByRole('row', { name: reference });
const comment = (page: Page) => page.getByRole('textbox', { name: 'Comment' });

/** Marks the document that page shows, and returns whether it still shows that one, which loading it again ends. */
async function marks(page: Page): Promise<() => Promise<boolean>> {
  await page.evaluate(() => document.documentElement.setAttribute('data-marked', ''));
  return () => page.evaluate(() => document.documentElement.hasAttribute('data-marked'));
}

/** Hides the tab of page, or shows it again, as the browser tells it to the page. */
const tabIs = (page: Page, state: 'hidden' | 'visible') =>
  page.evaluate((now) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => now });
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => now === 'hidden' });
    document.dispatchEvent(new Event('visibilitychange', { bubbles: true }));
  }, state);

for (const { place, path, shown } of [
  { place: 'the row of Home', path: '/', shown: (page: Page) => row(page, 'W-3') },
  { place: 'the page of the Work Item', path: '/work-items/W-3', shown: main },
]) {
  test(`running-tool-shown-live in ${place}`, async ({ page, events }) => {
    await answer(page, { workItems: [farewell, docs], pages: [pageOf(farewell)] });
    const reads = readsOf(page);
    await page.goto(path);
    await expect(shown(page)).toContainText('Add a farewell');
    const same = await marks(page);
    await reads.forget();
    const before = await shown(page).innerText();

    const other = works({ work_item: 'W-9', stage: 'audit', tool: { name: 'publish_changes', status: 'running' } });
    events.runs(works({ tool: { name: 'bash', status: 'running' } }), other);
    await expect(shown(page)).toContainText('bash');
    await expect(shown(page)).toContainText('develop');
    await expect(shown(page)).not.toContainText(/failed|succeeded/i);
    // What another Work Item does is not shown here.
    await expect(shown(page)).not.toContainText('publish_changes');

    events.runs(works({ tool: { name: 'bash', status: 'succeeded' }, steps_used: 7, step_limit: 40 }), other);
    await expect(shown(page)).toContainText(/\b7\s*(of|\/)\s*40\b/);
    await expect(shown(page)).toContainText(/succeeded|done|finished/i);
    events.runs(works({ tool: { name: 'get_work_item', status: 'failed' }, steps_used: 8, step_limit: 40 }));
    await expect(shown(page)).toContainText('get_work_item');
    await expect(shown(page)).toContainText(/failed/i);
    await expect(shown(page)).toContainText(/\b8\s*(of|\/)\s*40\b/);
    await expect(shown(page)).not.toContainText('bash');
    // Without a limit there is only what was used.
    events.runs(works({ steps_used: 3 }));
    await expect(shown(page)).toContainText(/\b3 steps|steps\D*\b3\b/i);
    await expect(shown(page)).not.toContainText(/get_work_item|undefined|NaN|\b40\b/);

    events.runs();
    await expect.poll(() => shown(page).innerText()).toBe(before);
    expect(await same()).toBe(true);
    // What an agent does is in the stream, so nothing is read for it.
    expect(reads.all()).toEqual([]);
  });
}

test('running-tool-shown-live fits a phone', async ({ page, events }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await showsPage(page, farewell);
  events.runs(
    works({ tool: { name: 'list_change_proposal_comments', status: 'running' }, steps_used: 7, step_limit: 40 }),
  );
  await page.goto('/work-items/W-3');
  await expect(page.getByText('list_change_proposal_comments')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('state-change-updates-open-page among what runs on Home', async ({ page, events }) => {
  await answer(page, { workItems: [farewell] });
  await page.goto('/');
  await expect(row(page, 'W-3')).toContainText('develop');
  const same = await marks(page);
  const running: Schemas['WorkItem'] = { ...docs, state: 'running' };
  // Somebody answered its question, and its agent did not go on yet.
  await answer(page, { workItems: [{ ...waits, title: 'Add a goodbye', active_stage: 'review' }, running] });
  await events.changed('W-3', 'W-2');
  await expect(row(page, 'W-3')).toContainText('Question answered');
  await expect(row(page, 'W-3')).toContainText('Add a goodbye');
  await expect(row(page, 'W-3')).toContainText('review');
  await expect(row(page, 'W-2')).toBeVisible();
  expect(await same()).toBe(true);
});

for (const width of [1280, 390]) {
  test(`state-change-updates-open-page under "Needs you", ${width} wide`, async ({ page, events }) => {
    await page.setViewportSize({ width, height: 844 });
    const entry: Schemas['InboxEntry'] = { work_item: waits, needed: [round] };
    const noted: Schemas['InboxEntry'] = {
      work_item: docs,
      needed: [{ kind: 'outcome', at, author: developer, stage: 'look', outcome: 'noted', text: 'The docs are fine.' }],
    };
    const handoff: Schemas['InboxEntry'] = {
      work_item: { ...docs, reference: 'W-4', title: 'Add a licence', state: 'human_handoff' },
      needed: [{ kind: 'human_handoff', at, author: developer, attempt: 1, text: 'The licence needs a decision.' }],
    };
    await answer(page, { inbox: [entry, noted] });
    await page.goto('/');
    await expect(page.getByText('Which tone?')).toBeVisible();
    const same = await marks(page);
    // The focus stays where a person has it, when another entry goes.
    const link = page.getByRole('link', { name: 'Look at the docs' });
    await link.focus();
    await answer(page, { inbox: [noted, handoff] });
    await events.changed('W-3', 'W-4');
    await expect(page.getByText('The licence needs a decision.')).toBeVisible();
    await expect(page.getByText('Which tone?')).toHaveCount(0);
    await expect(link).toBeFocused();
    expect(await same()).toBe(true);
  });
}

test('state-change-updates-open-page on the page of the Work Item', async ({ page, events }) => {
  await showsPage(page, waits, [round]);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'Send answers' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeVisible();
  const same = await marks(page);

  const answered: Schemas['TimelineEntry'] = {
    kind: 'answer',
    at,
    author: carl,
    reference: 'A1',
    target: 'R1',
    answers: [{ question: 'q-file', text: 'farewell.txt' }],
  };
  const ended: Schemas['WorkItem'] = {
    ...farewell,
    title: 'Add a goodbye',
    state: 'cancelled',
    active_stage: undefined,
  };
  const reopen: Schemas['Action'] = { kind: 'reopen', admissible: true, key: 'reopen-1' };
  await showsPage(page, ended, [{ ...round, open: undefined }, answered, said('Not needed now.')], [reopen]);
  await events.changed('W-3');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Add a goodbye');
  await expect(page.getByRole('article').filter({ hasText: 'farewell.txt' })).toBeVisible();
  await expect(page.getByText('Not needed now.')).toBeVisible();
  // What a person can do follows, too: somebody else answered the round and closed the Work Item.
  await expect(page.getByRole('button', { name: 'Send answers' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Reopen' })).toBeVisible();
  expect(await same()).toBe(true);
});

test('an update leaves what a person writes, chose, and looks at', async ({ page, events }) => {
  const before = Array.from({ length: 12 }, (_, index) => said(`Remark ${index + 1}.\n\nWith a second paragraph.`));
  await showsPage(page, waits, [...before, round]);
  await page.goto('/work-items/W-3#R1');
  const tone = page.getByRole('group', { name: 'Which tone?' });
  await tone.getByRole('button', { name: 'Warm' }).click();
  await tone.getByRole('textbox').fill('But short.');
  await (await openText(page, 'polish')).fill('Mind the commas.');
  await comment(page).fill('I began this.');
  await comment(page).evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(2, 7));
  const place = () => comment(page).evaluate((field) => Math.round(field.getBoundingClientRect().top));
  const top = await place();

  // Something new comes before what the person looks at, and after it.
  const [first = round, ...rest] = before;
  await showsPage(page, { ...waits, title: 'Add a goodbye' }, [
    first,
    said('Said by Carl.'),
    ...rest,
    round,
    said('Too.'),
  ]);
  await events.changed('W-3');
  await expect(page.getByText('Said by Carl.')).toBeVisible();
  await expect(comment(page)).toHaveValue('I began this.');
  await expect(comment(page)).toBeFocused();
  expect(
    await comment(page).evaluate((field: HTMLTextAreaElement) => [field.selectionStart, field.selectionEnd]),
  ).toEqual([2, 7]);
  await expect(tone.getByRole('textbox')).toHaveValue('But short.');
  await expect(tone.getByRole('button', { pressed: true })).toHaveText(/Warm/);
  await expect(page.getByRole('textbox', { name: /polish/ })).toHaveValue('Mind the commas.');
  // The entry after it may move it by its own height, and nothing scrolls the page away.
  expect(Math.abs((await place()) - top)).toBeLessThan(200);
});

test('an update does not go to the place of the address again', async ({ page, events }) => {
  const long = Array.from({ length: 20 }, (_, index) => said(`Remark ${index + 1}.\n\nWith a second paragraph.`));
  await showsPage(page, waits, [...long, round]);
  const reads = readsOf(page);
  await page.goto('/work-items/W-3#R1');
  await expect(page.getByRole('article').filter({ hasText: 'Which tone?' })).toBeInViewport();
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeAttached();
  await page.evaluate(() => window.scrollTo(0, 0));
  await showsPage(page, { ...waits, title: 'Add a goodbye' }, [...long, round], [close]);
  await events.changed('W-3');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Add a goodbye');
  await reads.passes(500);
  expect(await page.evaluate(() => window.scrollY)).toBe(0);
});

test('an update leaves an open question open', async ({ page, events }) => {
  await showsPage(page, waits, [round]);
  await page.goto('/work-items/W-3');
  await page.getByRole('group', { name: 'Which file?' }).getByRole('textbox').fill('farewell.txt');
  await page.getByRole('button', { name: 'Send answers' }).click();
  // It asks whether to send them without an answer to each question (U3).
  const dialog = page.getByRole('dialog').or(page.getByRole('alertdialog'));
  await expect(dialog).toBeVisible();
  await showsPage(page, waits, [round, said('Said by Carl.')]);
  await events.changed('W-3');
  await expect(page.getByText('Said by Carl.')).toBeAttached();
  await expect(dialog).toBeVisible();
});

test('an update keeps the filters of Home', async ({ page, events }) => {
  await answer(page, { workItems: [farewell, docs] });
  await page.goto('/');
  await page.getByLabel('Repository').selectOption('acme/gadgets');
  await answer(page, { workItems: [farewell, { ...docs, title: 'Read the docs' }] });
  await events.changed('W-2');
  await expect(row(page, 'W-2')).toContainText('Read the docs');
  await expect(page.getByLabel('Repository')).toHaveValue('acme/gadgets');
  await expect(row(page, 'W-3')).toHaveCount(0);
});

for (const { place, path, api, most } of [
  // It adds up every model call, so it is read at most every few seconds.
  { place: 'what runs', path: '/', api: '/api/work-items', most: 5 },
  { place: 'what needs a person', path: '/', api: '/api/inbox', most: 5 },
  { place: 'the page of a Work Item', path: '/work-items/W-3', api: pagePath, most: 9 },
]) {
  test(`many events are few reads of ${place}`, async ({ page, events }) => {
    const shows = (title: string) => showsIn(page, api, title);
    await shows('Add a farewell');
    const reads = readsOf(page);
    await page.goto(path);
    await expect(main(page)).toContainText('Add a farewell');
    await reads.forget();

    // Several at once are one read, and one more at most for what may have changed during it.
    await shows('Add a goodbye');
    for (let count = 0; count < 20; count++) {
      events.changedAtOnce('W-3');
    }
    await expect(main(page)).toContainText('Add a goodbye');
    await reads.passes(3000);
    expect(reads.of(api)).toBeLessThanOrEqual(2);
    await reads.forget();
    // Without a pause between them, the page still follows, and reads far less often than something changes.
    await shows('Say goodbye');
    const steady = setInterval(() => events.changedAtOnce('W-3'), 100);
    try {
      await expect(main(page)).toContainText('Say goodbye');
    } finally {
      clearInterval(steady);
    }
    await reads.passes(10_000, () => events.changedAtOnce('W-3'));
    expect(reads.of(api)).toBeLessThanOrEqual(most);
    await shows('Say farewell');
    // The last change is not lost.
    events.changedAtOnce('W-3');
    await reads.passes(3000);
    await expect(main(page)).toContainText('Say farewell');
  });
}

test('several events at once read what a person can do once', async ({ page, events }) => {
  await showsPage(page, farewell);
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(main(page)).toContainText('Add a farewell');
  await reads.forget();
  await showsPage(page, { ...waits, title: 'Add a goodbye' });
  for (let count = 0; count < 20; count++) {
    events.changedAtOnce('W-3', 'W-2');
  }
  await expect(main(page)).toContainText('Add a goodbye');
  await reads.passes(3000);
  expect(reads.of(actionsPath)).toBe(1);
});

test('a page reads nothing when another Work Item changes', async ({ page, events }) => {
  await showsPage(page, farewell);
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(main(page)).toContainText('Add a farewell');
  await expect.poll(events.open).toBe(1);
  await reads.forget();
  await events.changed('W-2');
  // The navigation counts all that wait.
  await expect.poll(() => reads.of('/api/inbox')).toBe(1);
  await reads.passes(3000);
  expect(reads.all().filter((path) => path !== '/api/inbox')).toEqual([]);
});

test('what a person can do is read again only after what can change it', async ({ page, events }) => {
  await showsPage(page, farewell, [], [close]);
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeVisible();
  await reads.forget();

  // Each read of the actions asks the Code Host about nine times, so a message and new texts cause none.
  const goodbye = { ...farewell, title: 'Add a goodbye' };
  await showsPage(page, goodbye, [said('Said by Carl.')], [close]);
  await events.changed('W-3');
  await expect(page.getByText('Said by Carl.')).toBeVisible();
  await reads.passes(3000);
  expect(reads.of(actionsPath)).toBe(0);

  let timeline = [said('Said by Carl.')];
  for (const [index, item] of [
    { ...goodbye, active_stage: 'review' },
    { ...goodbye, state: 'human_handoff' as const, active_stage: undefined },
  ].entries()) {
    const name = `polish ${index + 1}`;
    timeline = [...timeline, said(`Remark ${index + 1}.`)];
    await showsPage(page, item, timeline, [close, { ...polish, name }]);
    await events.changed('W-3');
    await expect(page.getByRole('button', { name, exact: true })).toBeVisible();
    await reads.passes(1500);
    expect(reads.of(actionsPath)).toBeLessThanOrEqual(2 * (index + 1));
  }
});

// The Stage and the state stay the same, but its last run is taken, or another person's Review waits, or the change was
// merged. A message changes nothing.
test('what a person can do is as new as the timeline', async ({ page, events }) => {
  const again: Schemas['Action'] = { kind: 'declared', name: 'again', admissible: true, key: 'again' };
  const runs = (count: number): Schemas['TimelineEntry'][] =>
    Array.from({ length: count }, () => ({ kind: 'stage_started', at, stage: 'planning' }));
  await showsPage(page, waits, runs(1), [again]);
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  const button = page.getByRole('button', { name: 'again' });
  await expect(button).toHaveAccessibleDescription('');
  await reads.forget();

  await showsPage(page, waits, [...runs(1), said('Said by Carl.')], [again]);
  await events.changed('W-3');
  await expect(page.getByText('Said by Carl.')).toBeVisible();
  await reads.passes(500);
  expect(reads.of(actionsPath)).toBe(0);

  const warning = 'the Stage planning used up its runs in this Attempt.';
  await showsPage(page, waits, [...runs(2), said('Said by Carl.')], [{ ...again, warning }]);
  await events.changed('W-3');
  await expect(button).toHaveAccessibleDescription(warning);
  expect(reads.of(actionsPath)).toBe(1);
});

// Neither has an entry in the timeline, nor changes the state.
test('what a person can do is read again once the change can be merged, and once it was', async ({ page, events }) => {
  const done = { ...farewell, state: 'completed' as const, active_stage: undefined };
  const shows = (changed: Partial<Schemas['WorkItemPage']>) =>
    answer(page, { pages: [{ ...pageOf(done), ...changed }], actions: { 'W-3': { actions: [close] } } });
  await shows({});
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeVisible();
  await reads.forget();
  for (const [index, changed] of [
    { after_merge: 'stays_open' as const },
    { work_item: { ...done, merged: true } },
  ].entries()) {
    await shows(changed);
    await events.changed('W-3');
    await expect.poll(() => reads.of(actionsPath)).toBe(index + 1);
  }
});

for (const { place, path, api } of [
  { place: 'what runs', path: '/', api: '/api/work-items' },
  { place: 'what needs a person', path: '/', api: '/api/inbox' },
  { place: 'the page of a Work Item', path: '/work-items/W-3', api: actionsPath },
]) {
  test(`a hidden tab leaves ${place} alone, and reads it once when it is shown again`, async ({ page, events }) => {
    const shows = (title: string) => showsIn(page, api, title);
    await shows('Add a farewell');
    const reads = readsOf(page);
    await page.goto(path);
    await expect(main(page)).toContainText('Add a farewell');
    await expect.poll(events.open).toBe(1);
    await reads.forget();

    await tabIs(page, 'hidden');
    // A browser has six connections to a host over HTTP/1.1, which many tabs would use up.
    await expect.poll(events.open).toBe(0);
    await shows('Add a goodbye');
    await events.changed('W-3');
    await reads.passes(3000);
    expect(reads.all()).toEqual([]);

    await tabIs(page, 'visible');
    await expect(main(page)).toContainText('Add a goodbye');
    await expect.poll(events.open).toBe(1);
    await reads.passes(3000);
    expect(reads.of(api)).toBe(1);
  });
}

// A laptop that wakes up shows the tab before its network is there.
test('what a person can do is read once the page could be read again after the tab was shown', async ({
  page,
  events,
}) => {
  await showsPage(page, farewell, [], [close]);
  const reads = readsOf(page);
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeVisible();
  await expect.poll(events.open).toBe(1);
  // The answer to the read at the opening of the stream would come after the tab is shown.
  await reads.forget();
  await tabIs(page, 'hidden');
  await expect.poll(events.open).toBe(0);

  await showsPage(page, farewell, [], [close, polish]);
  let away = true;
  await page.route('**/api/work-items/**', (route) =>
    away ? route.fulfill({ status: 500, json: { error: 'It could not be read.' } }) : route.fallback(),
  );
  const asked = events.asked();
  await tabIs(page, 'visible');
  await reads.passes(3000);
  // Once for the tab, and again after the read that failed.
  expect(events.asked()).toBeGreaterThan(asked + 1);
  away = false;
  await reads.passes(longestRetry);
  await expect(page.getByRole('button', { name: 'polish' })).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('what a person can do is read once the page could be read again after a write', async ({ page, events }) => {
  await showsPage(page, farewell, [], [close]);
  const reads = readsOf(page);
  let away = false;
  await decides(page, 'W-3/comments', async () => {
    away = true;
    await showsPage(page, farewell, [said('Hello.')], [close, polish]);
    await page.route('**/api/work-items/W-3{,/actions,/workflows}', (route) =>
      away ? route.fulfill({ status: 500, json: { error: 'It could not be read.' } }) : route.fallback(),
    );
    return { accepted: true, by: ann };
  });
  await page.goto('/work-items/W-3');
  await expect(page.getByRole('button', { name: 'Close', exact: true })).toBeVisible();
  await expect.poll(events.open).toBe(1);
  await reads.forget();

  await comment(page).fill('Hello.');
  const asked = events.asked();
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(page.getByRole('heading', { name: 'The page may be out of date' })).toBeVisible();
  await reads.passes(3000);
  expect(events.asked()).toBeGreaterThan(asked);
  expect(reads.of(actionsPath)).toBe(0);
  away = false;
  await reads.passes(longestRetry);
  await expect(page.getByRole('button', { name: 'polish' })).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

for (const { place, path, api } of [
  { place: 'what runs', path: '/', api: '/api/work-items' },
  { place: 'what needs a person', path: '/', api: '/api/inbox' },
  { place: 'the page of a Work Item', path: '/work-items/W-3', api: pagePath },
]) {
  test(`${place} misses nothing when the stream breaks`, async ({ page, events }) => {
    const shows = (title: string) => showsIn(page, api, title);
    await shows('Add a farewell');
    const reads = readsOf(page);
    events.runs(works({ tool: { name: 'bash', status: 'running' } }));
    await page.goto(path);
    await expect(main(page)).toContainText('Add a farewell');
    await expect.poll(events.open).toBe(1);
    const same = await marks(page);

    // While Omnigrex restarts, the proxy answers in its place, and nobody tells what changes.
    events.answers('with an error');
    const asked = events.asked();
    events.breakOff();
    await expect(main(page)).not.toContainText('bash');
    await shows('Add a goodbye');
    events.runs();
    await reads.passes(4000);
    expect(events.asked()).toBeGreaterThan(asked);
    // What the page has stays, and it does not ask without a pause.
    await expect(main(page)).toContainText(/Add a (farewell|goodbye)/);
    expect(events.asked() - asked).toBeLessThanOrEqual(10);

    events.answers('at once');
    await reads.passes(longestRetry);
    await expect(main(page)).toContainText('Add a goodbye');
    await expect.poll(events.open).toBe(1);
    await expect(main(page)).not.toContainText('bash');
    expect(await same()).toBe(true);
  });
}

test('nothing is missed while the stream opens, and nothing waits for it', async ({ page, events }) => {
  events.answers('later');
  await showsPage(page, farewell);
  await page.goto('/work-items/W-3');
  await expect(main(page)).toContainText('Add a farewell');
  await expect.poll(events.asked).toBe(1);
  await showsPage(page, { ...farewell, title: 'Add a goodbye' });
  events.answers('at once');
  await expect(main(page)).toContainText('Add a goodbye');
});

test('what a person sends is there although the stream tells it, too', async ({ page, events }) => {
  await showsPage(page, farewell);
  const reads = readsOf(page);
  await page.route('**/api/work-items/W-3/comments', async (route) => {
    await showsPage(page, farewell, [{ ...said('Go on.'), author: ann }]);
    // The stream can be faster than the answer.
    await events.changed('W-3');
    await reads.passes(300);
    return route.fulfill({ json: { accepted: true, by: ann } satisfies Schemas['ActionResult'] });
  });
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  await comment(page).fill('Go on.');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(page.getByRole('article').filter({ hasText: 'Go on.' })).toHaveCount(1);
  await expect(comment(page)).toHaveValue('');
});
