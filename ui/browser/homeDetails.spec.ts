import type { Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';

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
  const waits = (reference: string) => ({
    work_item: workItem({ reference, title: `Look at ${reference}`, state: 'idle' }),
    needed: [],
  });
  await answer(page, { inbox: [waits('W-4'), waits('W-5')], involved: ['W-4'] });
  await page.goto('/');
  await expect(needsYou(page).getByRole('listitem')).toHaveCount(2);
  await page.getByRole('checkbox', { name: 'Only involving me' }).check();
  await expect(needsYou(page).getByRole('listitem')).toHaveCount(1);
  await page.getByText('Other Work Items').click();
  await expect(page).toHaveURL('/?involving_me=true&state=closed');
  await expect(page.getByLabel('State')).toBeVisible();

  await page.goBack();
  await expect(page.getByLabel('State')).toHaveCount(0);
  await answer(page, { inbox: [waits('W-4'), waits('W-5'), waits('W-6')], involved: ['W-4'] });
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

test('what an agent wrote stands on Home as plain words, without its HTML', async ({ page }) => {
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
  await expect(needsYou(page)).toContainText('It is bold.');
  await expect(page.locator('main img, main a[href^="javascript"]')).toHaveCount(0);
});
