import type { Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { phone } from './appShell';
import { readsOf, test } from './events';

// What the acceptance tests of Home in home.spec.ts leave open.

const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };
const twoHoursAgo = () => new Date(Date.now() - 125 * 60_000).toISOString();

const workItem = (
  item: Pick<Schemas['WorkItem'], 'reference' | 'title' | 'state'> & Partial<Schemas['WorkItem']>,
): Schemas['WorkItem'] => ({ repository: 'acme/widgets', workflow: 'delivery', ...item });

const workItems = (): Schemas['WorkItem'][] => [
  workItem({
    reference: 'W-3',
    title: 'Add a farewell',
    state: 'running',
    active_stage: 'review',
    change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
    started_at: twoHoursAgo(),
  }),
  workItem({
    reference: 'W-2',
    title: 'Look at the docs',
    state: 'running',
    repository: 'acme/gadgets',
    workflow: 'audit',
  }),
];

const reported = (text: string): Schemas['TimelineEntry'] => ({
  kind: 'outcome',
  at: '2026-12-20T09:00:00Z',
  author: developer,
  stage: 'develop',
  outcome: 'noted',
  text,
});

const rows = (page: Page) => page.getByRole('rowheader');
const needsYou = (page: Page) => page.getByRole('region', { name: 'Needs you' });
const running = (page: Page) => page.getByRole('region', { name: 'Running' });

const waits = (item: Schemas['WorkItem'], ...needed: Schemas['TimelineEntry'][]): Schemas['InboxEntry'] => ({
  work_item: item,
  needed,
});

/** Has every read of path fail from now on, which `answer` ends. */
const fails = (page: Page, path: string) =>
  page.route(path, (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));

const wholeInbox = '**/api/inbox';
/** The clock of a page goes on in many short steps, between which the answers can come. */
const steps = { intervals: [50], timeout: 20_000 };
const behind = (page: Page) => page.getByText('This page does not update by itself now.');

test('each column of what runs has its name, and a link to a Change Proposal gives the Code Host no hold on the page', async ({
  page,
}) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/');
  await expect(page.getByRole('columnheader')).toHaveText(['Work Item', 'Stage', 'Change Proposal', 'Started']);
  await expect(page.getByRole('link', { name: 'Pull Request #7' })).toHaveAttribute('rel', 'noopener noreferrer');
});

test('Back goes through the changes of the filters, and one button resets those of all lists', async ({ page }) => {
  await answer(page, { workItems: workItems(), involved: [] });
  await page.goto('/');
  await page.getByLabel('Repository').selectOption('acme/gadgets');
  await expect(page).toHaveURL('/?repository=acme%2Fgadgets');
  await expect(rows(page)).toHaveText([/Look at the docs/]);
  await expect(page.getByLabel('Repository').getByRole('option')).toHaveText([
    'All repositories',
    'acme/gadgets',
    'acme/widgets',
  ]);
  await page.getByLabel('Workflow').selectOption('delivery');
  await expect(page).toHaveURL('/?repository=acme%2Fgadgets&workflow=delivery');
  await expect(page.getByRole('region', { name: 'Running' })).toContainText('Nothing here matches the filters.');

  await page.goBack();
  await expect(page).toHaveURL('/?repository=acme%2Fgadgets');
  await expect(rows(page)).toHaveText([/Look at the docs/]);
  await page.goForward();
  await expect(rows(page)).toHaveCount(0);

  // It leaves what is no filter of all lists.
  await page.getByRole('checkbox', { name: 'Only involving me' }).check();
  await page.getByText('Other Work Items').click();
  await page.getByRole('button', { name: 'Reset filters' }).click();
  await expect(page).toHaveURL('/?involving_me=true&state=closed');
  await expect(rows(page)).toHaveCount(2);
  await expect(page.getByRole('button', { name: 'Reset filters' })).toHaveCount(0);
});

test('Back switches "Only involving me" off, closes the other Work Items, and shows all that waits anew', async ({
  page,
}) => {
  const idle = (reference: string) => waits(workItem({ reference, title: `Look at ${reference}`, state: 'idle' }));
  await answer(page, { inbox: [idle('W-4'), idle('W-5')], involved: ['W-4'] });
  await page.goto('/');
  await expect(needsYou(page).getByRole('listitem')).toHaveCount(2);
  await page.getByRole('checkbox', { name: 'Only involving me' }).check();
  await expect(needsYou(page).getByRole('listitem')).toHaveCount(1);
  await page.getByText('Other Work Items').click();
  await expect(page).toHaveURL('/?involving_me=true&state=closed');
  await expect(page.getByLabel('State')).toBeVisible();

  await page.goBack();
  await expect(page.getByLabel('State')).toHaveCount(0);
  await answer(page, { inbox: [idle('W-4'), idle('W-5'), idle('W-6')], involved: ['W-4'] });
  await page.goBack();
  await expect(page.getByRole('checkbox', { name: 'Only involving me' })).not.toBeChecked();
  await expect(needsYou(page).getByRole('listitem')).toHaveCount(3);
});

test('the address keeps the state and the order of the other Work Items, which say what the state means', async ({
  page,
}) => {
  const other = (reference: string, title: string, state: Schemas['WorkItemState']) =>
    workItem({ reference, title, state });
  await answer(page, {
    workItems: [
      other('W-9', 'Add a map', 'completed'),
      other('W-10', 'Add a legend', 'completed'),
      other('W-11', 'Add a scale', 'dormant'),
    ],
  });
  const titles = page.getByRole('group').getByRole('listitem').getByRole('link');
  for (const { state, means, shown } of [
    {
      state: 'completed',
      means: 'Completed: The Workflow ended with its result.',
      shown: ['Add a legend', 'Add a map'],
    },
    {
      state: 'dormant',
      means: 'Dormant: Reopened after it was closed, and nothing was started since.',
      shown: ['Add a scale'],
    },
  ]) {
    await page.goto(`/?state=${state}`);
    await expect(page.getByLabel('State')).toHaveValue(state);
    await expect(page.getByText(means)).toBeVisible();
    await expect(titles).toHaveText(shown);
  }

  await page.goto('/?state=completed');
  await page.getByLabel('Order').selectOption('Oldest first');
  await expect(page).toHaveURL('/?state=completed&order=oldest');
  await page.reload();
  await expect(titles).toHaveText(['Add a map', 'Add a legend']);
  await page.getByText('Other Work Items').click();
  await expect(page).toHaveURL('/');
});

test('the elapsed time counts on', async ({ page }) => {
  await page.clock.install();
  await answer(page, { workItems: workItems() });
  await page.goto('/');

  await expect(page.getByText('2 h 5 min ago')).toBeVisible();
  await page.clock.runFor(120_000);
  await expect(page.getByText('2 h 7 min ago')).toBeVisible();
});

test('a failure says what went wrong and can be tried again', async ({ page }) => {
  await answer(page, {});
  await page.route('**/api/work-items*', (route) =>
    route.fulfill({ status: 500, json: { error: 'Omnigrex could not read the Work Items. Try again.' } }),
  );
  await page.goto('/');
  await expect(page.getByRole('alert')).toContainText('Omnigrex could not read the Work Items.');

  await answer(page, { workItems: workItems() });
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(rows(page)).toHaveCount(2);
});

test('when nobody can tell what needs a person, each active Work Item is among those that run, with its state', async ({
  page,
}) => {
  const waiting = [
    workItem({ reference: 'W-4', title: 'Add a licence', state: 'waiting_for_input' }),
    workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' }),
    workItem({ reference: 'W-6', title: 'Draw a logo', state: 'waiting_for_input', merged: true }),
  ];
  await answer(page, { workItems: [...waiting, ...workItems()] });
  await page.route('**/api/inbox*', (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));
  await page.goto('/');
  for (const { reference, state } of [
    { reference: 'W-4', state: 'Waiting for input' },
    { reference: 'W-5', state: 'Idle' },
    { reference: 'W-6', state: 'No answer needed' },
    { reference: 'W-3', state: 'review' },
  ]) {
    await expect(page.getByRole('row', { name: reference })).toContainText(state);
  }
});

test('nothing runs on Home before it is known what needs a person', async ({ page }) => {
  const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
  await answer(page, { workItems: [idle, ...workItems()], inbox: [{ work_item: idle, needed: [] }] });
  const answered = Promise.withResolvers<void>();
  await page.route('**/api/inbox', async (route) => {
    await answered.promise;
    await route.fallback();
  });
  const read = page.waitForResponse('**/api/work-items');
  await page.goto('/');
  await (await read).finished();
  await expect(page.getByLabel('Workflow').getByRole('option', { name: 'audit' })).toHaveCount(1);
  await expect(page.getByRole('region', { name: 'Running' })).toHaveText(/^Running\s*Loading…$/);
  answered.resolve();
  await expect(rows(page)).toHaveCount(2);
});

test('what an agent wrote stands on Home as plain words, and its HTML as it was written', async ({ page }) => {
  const text =
    'It is **bold**.\n\n<img src="/missing.png" onerror="window.ran = true"> [bad](javascript:window.ran=true)';
  await answer(page, {
    inbox: [
      {
        work_item: workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' }),
        needed: [reported(text)],
      },
    ],
  });
  await page.goto('/');
  await expect(needsYou(page)).toContainText('It is bold. <img src="/missing.png" onerror="window.ran = true"> bad');
  await expect(page.locator('main img, main a[href^="javascript"]')).toHaveCount(0);
});

test('the Markdown of a question stands on Home as plain words', async ({ page }) => {
  const asked: Schemas['TimelineEntry'] = {
    kind: 'question_round',
    at: '2026-12-20T09:00:00Z',
    author: developer,
    reference: 'R1',
    open: true,
    questions: [{ id: 'q', text: 'Is `README.md` the **right** [place](https://code.example/readme)?' }],
  };
  const item = workItem({ reference: 'W-4', title: 'Add a licence', state: 'waiting_for_input' });
  await answer(page, { inbox: [waits(item, asked)] });
  await page.goto('/');
  await expect(needsYou(page)).toContainText('Is README.md the right place?');
  await expect(needsYou(page).getByRole('link', { name: 'place', exact: true })).toHaveCount(0);
});

test('on a phone the questions come before a long introduction', async ({ page }) => {
  await page.setViewportSize(phone);
  const asked: Schemas['TimelineEntry'] = {
    kind: 'question_round',
    at: '2026-12-20T09:00:00Z',
    author: developer,
    reference: 'R1',
    open: true,
    text: 'I read the guides and compared how they name the files. '.repeat(8),
    questions: [{ id: 'q', text: 'Which file?' }],
  };
  const item = workItem({ reference: 'W-4', title: 'Add a licence', state: 'waiting_for_input' });
  await answer(page, { inbox: [waits(item, asked)] });
  await page.goto('/');
  // Only the first two lines are shown.
  await expect(needsYou(page).getByText('I read the guides')).toHaveText(/^\s*Which file\?\s+I read the guides/);
});

test('an entry of which Omnigrex tells no more says how long it waits and what to do', async ({ page }) => {
  await page.clock.install({ time: Date.parse('2026-12-28T12:00:00Z') });
  const states = [
    { state: 'waiting_for_input', says: 'An agent asked a question. Answer it, so that the work goes on.' },
    { state: 'human_handoff', says: 'The work stopped. Look at the reason, and resume it.' },
    { state: 'idle', says: 'Nothing runs now. Choose how the work goes on.' },
    { state: 'completed', says: 'A person now merges Pull Request #7.' },
  ] as const;
  await answer(page, {
    inbox: states.map(({ state }, index) =>
      waits(
        workItem({
          reference: `W-${index + 4}`,
          title: 'Add a licence',
          state,
          change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
          started_at: '2026-12-28T11:00:00Z',
        }),
      ),
    ),
  });
  await page.goto('/');
  const entries = needsYou(page).getByRole('listitem');
  await expect(entries).toHaveCount(states.length);
  for (const [index, { says }] of states.entries()) {
    await expect(entries.nth(index)).toContainText('waits 1 h');
    await expect(entries.nth(index)).toContainText(says);
  }
});

test.describe('an inbox whose last read failed hides nothing and claims nothing', () => {
  const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
  const mine = workItem({ reference: 'W-4', title: 'Add a licence', state: 'idle' });

  test('a Work Item of somebody else that goes on is among those that run', async ({ page, events }) => {
    const before = { workItems: [idle, mine], inbox: [waits(idle), waits(mine)], involved: ['W-4'] };
    await answer(page, before);
    await page.goto('/?involving_me=true');
    await expect(needsYou(page).getByRole('listitem')).toHaveText([/W-4/]);
    await expect(running(page)).toContainText('No Work Item is running.');
    await expect.poll(events.open).toBe(1);

    await answer(page, { ...before, workItems: [{ ...idle, state: 'running', active_stage: 'develop' }, mine] });
    await fails(page, wholeInbox);
    await events.changed('W-5');
    // The one that the person sees under "Needs you" is not there, too, also while nobody can tell all that waits.
    await expect(rows(page)).toHaveText([/W-5/]);
    await expect(needsYou(page).getByRole('listitem')).toHaveText([/W-4/]);
  });

  for (const { what, more } of [
    { what: 'of everybody', more: '' },
    { what: 'of the person', more: '&involving_me=true' },
  ]) {
    test(`a Work Item runs although a filter hides an old entry of it, in the inbox ${what}`, async ({
      page,
      events,
    }) => {
      const planned = workItem({ reference: 'W-5', title: 'Look at the names', state: 'completed', workflow: 'audit' });
      const before = { workItems: workItems(), inbox: [waits(planned)], involved: ['W-5'] };
      await answer(page, before);
      await page.goto(`/?workflow=delivery${more}`);
      await expect(rows(page)).toHaveText([/W-3/]);
      await expect(needsYou(page)).toContainText('Nothing here matches the filters.');
      await expect.poll(events.open).toBe(1);

      // Somebody starts the next Workflow on it.
      const goesOn = workItem({ reference: 'W-5', title: 'Look at the names', state: 'running' });
      await answer(page, { ...before, workItems: [goesOn, ...workItems()] });
      await fails(page, '**/api/inbox*');
      await events.changed('W-5');
      await expect(rows(page)).toHaveText([/W-5/, /W-3/]);

      // Without the filter the old entry is shown, so the Work Item is there and not among those that run.
      await page.getByRole('button', { name: 'Reset filters' }).click();
      await expect(needsYou(page).getByRole('listitem')).toHaveText([/W-5/]);
      await expect(rows(page)).toHaveText([/W-3/, /W-2/]);
    });
  }

  test('the filters offer the values of every list, also of what only one of them has', async ({ page, events }) => {
    const before = workItem({ reference: 'W-5', title: 'Look at the names', state: 'completed', workflow: 'triage' });
    await answer(page, { inbox: [waits(before)] });
    await page.goto('/');
    await expect(needsYou(page).getByRole('listitem')).toHaveText([/W-5/]);
    await expect.poll(events.open).toBe(1);
    await answer(page, {
      workItems: [{ ...before, state: 'running', workflow: 'delivery' }],
      inbox: [waits(before)],
    });
    await fails(page, wholeInbox);
    await events.changed('W-5');
    await expect(page.getByLabel('Workflow').getByRole('option')).toHaveText(['All Workflows', 'delivery', 'triage']);
  });

  test('a question that opens meanwhile does not count as answered', async ({ page, events }) => {
    await answer(page, { workItems: [{ ...mine, state: 'running', active_stage: 'develop' }] });
    await page.goto('/');
    await expect(page.getByRole('row', { name: 'W-4' })).toContainText('develop');
    await expect.poll(events.open).toBe(1);

    await answer(page, { workItems: [{ ...mine, state: 'waiting_for_input', active_stage: 'develop' }] });
    await fails(page, wholeInbox);
    await events.changed('W-4');
    await expect(page.getByRole('row', { name: 'W-4' })).toContainText('Waiting for input');
    await expect(page.getByRole('row', { name: 'W-4' })).not.toContainText('Question answered');
  });
});

test('an answered question has no colour, since it needs nobody', async ({ page }) => {
  const asked = workItem({ reference: 'W-4', title: 'Add a licence', state: 'waiting_for_input' });
  await answer(page, { workItems: [asked, ...workItems()] });
  await page.goto('/');
  const row = page.getByRole('row', { name: 'W-4' });
  await expect(row).toContainText('Question answered');
  const quiet = await row.getByText('None yet').evaluate((text) => getComputedStyle(text).color);
  await expect(row.locator('svg')).toHaveCSS('color', quiet);
  await expect(page.getByRole('row', { name: 'W-2' }).locator('svg')).not.toHaveCSS('color', quiet);
});

const asleep = workItem({
  reference: 'W-9',
  title: 'Sort the lists',
  state: 'closed',
  repository: 'acme/tools',
  workflow: 'triage',
});

for (const { what, path, api, ready } of [
  {
    what: 'the narrowed inbox',
    path: '/?involving_me=true',
    api: '**/api/inbox?involving_me=true',
    ready: 'Look at the names',
  },
  {
    what: 'the other Work Items',
    path: '/?state=closed',
    api: '**/api/work-items?state=closed',
    ready: 'Sort the lists',
  },
]) {
  test(`the page says that it does not update when ${what} cannot be read anew, until it no longer shows them`, async ({
    page,
    events,
  }) => {
    await page.clock.install();
    const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
    await answer(page, { workItems: [asleep, ...workItems()], inbox: [waits(idle)], involved: ['W-5'] });
    await page.goto(path);
    await expect(page.getByRole('link', { name: ready })).toBeVisible();
    await expect.poll(events.open).toBe(1);
    await fails(page, api);
    await events.changed('W-5');
    await expect
      .poll(async () => {
        // A stream without a word for 40 seconds would end by itself, and the page would say so for that reason.
        events.runs();
        await page.clock.runFor(2000);
        return behind(page).count();
      }, steps)
      .toBe(1);
    await expect(page.getByRole('link', { name: ready })).toBeVisible();

    if (path.includes('state')) {
      await page.getByText('Other Work Items').click();
    } else {
      await page.getByRole('checkbox', { name: 'Only involving me' }).uncheck();
    }
    await expect
      .poll(async () => {
        await page.clock.runFor(2000);
        return behind(page).count();
      }, steps)
      .toBe(0);
  });
}

test('the filters offer what only the other Work Items have', async ({ page }) => {
  await answer(page, { workItems: [asleep, ...workItems()] });
  await page.goto('/');
  await expect(rows(page)).toHaveCount(2);
  await expect(page.getByLabel('Repository').getByRole('option', { name: 'acme/tools' })).toHaveCount(0);
  await page.getByText('Other Work Items').click();
  await expect(page.getByLabel('Repository').getByRole('option', { name: 'acme/tools' })).toHaveCount(1);
  await expect(page.getByLabel('Workflow').getByRole('option', { name: 'triage' })).toHaveCount(1);
});

test('who hears the page learns what a filter leaves, and nothing at an update that changes nothing', async ({
  page,
  events,
}) => {
  const told = page.getByRole('status').and(page.locator('.sr-only'));
  /** Counts how often the page changed what it tells. */
  const spoken = () => told.evaluate((region) => Number(region.getAttribute('data-spoken')));
  const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
  const shown = { workItems: [asleep, ...workItems()], inbox: [waits(idle)], involved: [] };
  await answer(page, shown);
  await page.goto('/');
  await expect(rows(page)).toHaveCount(2);
  await expect(told).toHaveText('');
  await told.evaluate((region) => {
    let count = 0;
    new MutationObserver(() => region.setAttribute('data-spoken', String(++count))).observe(region, {
      childList: true,
      characterData: true,
      subtree: true,
    });
  });

  await page.getByLabel('Repository').selectOption('acme/widgets');
  await expect(told).toHaveText('Needs you: 1. Running: 1.');
  expect(await spoken()).toBe(1);
  // The numbers are the same, but the choice is another one.
  await page.getByLabel('Workflow').selectOption('delivery');
  await expect.poll(spoken).toBe(2);
  await page.getByLabel('Repository').selectOption('acme/gadgets');
  await expect(told).toHaveText('Nothing matches the filters.');
  await page.getByRole('button', { name: 'Reset filters' }).click();
  await expect(told).toHaveText('Needs you: 1. Running: 2.');
  await page.getByText('Other Work Items').click();
  await expect(told).toHaveText('Needs you: 1. Running: 2. Other Work Items: 1.');
  await page.getByRole('checkbox', { name: 'Only involving me' }).check();
  await expect(told).toHaveText('Needs you: 0. Running: 2. Other Work Items: 1.');

  const before = await spoken();
  await answer(page, { ...shown, workItems: [asleep, ...workItems().slice(0, 1)] });
  await events.changed('W-2');
  await expect(rows(page)).toHaveCount(1);
  expect(await spoken()).toBe(before);
});

test('a person who resets the filters with the keyboard goes on at them', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  const reset = page.getByRole('button', { name: 'Reset filters' });
  await page.goto('/?repository=acme%2Fgadgets');
  await reset.press('Enter');
  await expect(page.getByLabel('Repository')).toBeFocused();

  await page.setViewportSize(phone);
  const filter = page.getByRole('button', { name: 'Filter', exact: true });
  await page.goto('/?repository=acme%2Fgadgets');
  await filter.click();
  await expect(page.getByLabel('Repository')).toBeHidden();
  await reset.press('Enter');
  await expect(filter).toBeFocused();
});

test.describe('with a finger', () => {
  test.use({ hasTouch: true, isMobile: true });

  for (const viewport of [phone, { width: 844, height: 390 }, { width: 1024, height: 768 }]) {
    test(`each title and each Change Proposal is high enough to hit, ${viewport.width} wide`, async ({ page }) => {
      await page.setViewportSize(viewport);
      const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
      await answer(page, { workItems: [asleep, ...workItems()], inbox: [waits(idle)] });
      await page.goto('/?state=closed');
      const names = ['Look at the names', 'Add a farewell', 'Look at the docs', 'Sort the lists', 'Pull Request #7'];
      for (const name of names) {
        const link = page.getByRole('main').getByRole('link', { name });
        await expect(link).toBeVisible();
        expect((await link.boundingBox())?.height, name).toBeGreaterThanOrEqual(44);
      }
    });
  }
});

test('on a phone a Work Item that runs shows its repository and its Change Proposal', async ({ page }) => {
  await page.setViewportSize(phone);
  await answer(page, { workItems: workItems() });
  await page.goto('/');
  const item = running(page).getByRole('listitem').filter({ hasText: 'W-3' });
  await expect(item.getByText('acme/widgets')).toBeVisible();
  await expect(item.getByRole('link', { name: 'Pull Request #7' })).toHaveAttribute(
    'href',
    'https://code.example/acme/widgets/pull/7',
  );
});

test('on a phone a state without a Stage begins where a Stage does', async ({ page }) => {
  await page.setViewportSize(phone);
  const asked = workItem({ reference: 'W-4', title: 'Add a licence', state: 'waiting_for_input' });
  await answer(page, { workItems: [asked, ...workItems()] });
  await page.goto('/');
  const left = async (text: string) => (await running(page).getByText(text, { exact: true }).boundingBox())?.x;
  await expect(running(page).getByText('Question answered')).toBeVisible();
  expect(await left('Question answered')).toBe(await left('review'));
});

test('who hears the page is told nothing of a list that could not be loaded', async ({ page }) => {
  const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
  await answer(page, { inbox: [waits(idle)] });
  await fails(page, '**/api/work-items');
  await page.goto('/');
  await expect(page.getByRole('alert')).toBeVisible();
  await page.getByLabel('Repository').selectOption('acme/widgets');
  await expect(page.getByRole('status').and(page.locator('.sr-only'))).toHaveText('Needs you: 1.');
});

test('who hears the page learns the numbers, and of no filter, when there is none', async ({ page }) => {
  const idle = workItem({ reference: 'W-5', title: 'Look at the names', state: 'idle' });
  await answer(page, { inbox: [waits(idle)], involved: [] });
  await page.goto('/');
  await expect(needsYou(page).getByRole('listitem')).toHaveCount(1);
  await page.getByRole('checkbox', { name: 'Only involving me' }).check();
  await expect(page.getByRole('status').and(page.locator('.sr-only'))).toHaveText('Needs you: 0. Running: 0.');
});

test('a change reaches both lists after the same pause', async ({ page, events }) => {
  const start = Date.parse('2026-12-28T12:00:00Z');
  await page.clock.install({ time: start });
  await answer(page, { workItems: workItems() });
  const reads = readsOf(page);
  const both = () => [reads.of('/api/inbox'), reads.of('/api/work-items')];
  /** Tells of a change, and waits until the page knows it, which the step beside it shows. */
  const changed = async (step: number) => {
    events.changedAtOnce('W-3');
    events.runs({ work_item: 'W-3', stage: 'review', steps_used: step });
    await expect(page.getByText(`${step} steps`)).toBeVisible();
  };
  await page.goto('/');
  await expect(rows(page)).toHaveCount(2);
  await expect.poll(events.open).toBe(1);
  // From here on, the time goes on only where the test says so. After 40 seconds of silence the stream would end.
  await page.clock.pauseAt(start + 30_000);
  // The pause after the last read of the beginning is over then, too.
  await reads.forget();

  await changed(11);
  await page.clock.runFor(500);
  await expect.poll(both).toEqual([1, 1]);
  await reads.answered();
  await changed(12);
  await page.clock.runFor(2300);
  // What the page learns now, it shows after it asked for whatever was due before.
  await changed(13);
  expect(both()).toEqual([1, 1]);
  await page.clock.runFor(1000);
  await expect.poll(both).toEqual([2, 2]);
});
