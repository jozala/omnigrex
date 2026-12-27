import type { WorkItem } from '../src/api/client';
import { answer, expect, test } from './api';

const twoHoursAgo = () => new Date(Date.now() - 125 * 60_000).toISOString();

const tokens = { input_tokens: 1200, output_tokens: 340, cache_read_tokens: 0, cache_write_tokens: 0 };

const workItems = (): WorkItem[] => [
  {
    reference: 'W-3',
    title: 'Add a farewell',
    repository: 'acme/widgets',
    workflow: 'delivery',
    state: 'waiting_for_input',
    active_stage: 'review',
    change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
    ci_outcome: 'passed',
    started_at: twoHoursAgo(),
    usage: { ...tokens, cost: '4.2', models: [{ model: 'openai/gpt-6.1-sol', ...tokens, cost: '4.2' }] },
  },
  { reference: 'W-2', title: 'Look at the docs', repository: 'acme/gadgets', workflow: 'audit', state: 'idle' },
  { reference: 'W-1', title: 'Add a logo', repository: 'acme/widgets', state: 'not_started' },
  {
    reference: 'W-0',
    title: 'Add a banner',
    repository: 'acme/widgets',
    workflow: 'delivery',
    state: 'human_handoff',
    ci_outcome: 'failed',
  },
];

test('the overview lists the active Work Items', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/');

  await expect(page.getByText('Signed in as Ann Nowak')).toBeVisible();
  await expect(page.getByRole('status')).toHaveText('2 Work Items');
  const row = page.getByRole('row', { name: 'W-3' });
  await expect(row.getByRole('rowheader')).toHaveText('W-3 Add a farewell');
  await expect(row.getByRole('cell')).toHaveText([
    'acme/widgets',
    'delivery',
    'Waiting for input',
    'review',
    'Pull Request #7',
    'Passed',
    '2 h 5 min ago',
    '$4.20',
  ]);
  const proposal = row.getByRole('link', { name: 'Pull Request #7' });
  await expect(proposal).toHaveAttribute('href', 'https://code.example/acme/widgets/pull/7');
  await expect(proposal).toHaveAttribute('rel', 'noopener noreferrer');
  await expect(page.getByRole('row', { name: 'W-1' })).toHaveCount(0);
});

test('the filters narrow the list and stay in the address', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/');

  await page.getByLabel('Repository').selectOption('acme/gadgets');
  await expect(page).toHaveURL('/?repository=acme%2Fgadgets');
  await expect(page.getByRole('rowheader')).toHaveText(['W-2 Look at the docs']);
  await expect(page.getByLabel('Repository').getByRole('option')).toHaveText([
    'All repositories',
    'acme/gadgets',
    'acme/widgets',
  ]);

  await page.reload();
  await expect(page.getByLabel('Repository')).toHaveValue('acme/gadgets');
  await expect(page.getByRole('rowheader')).toHaveText(['W-2 Look at the docs']);

  await page.goBack();
  await expect(page.getByRole('rowheader')).toHaveCount(2);

  await page.getByLabel('Workflow').selectOption('delivery');
  await expect(page).toHaveURL('/?workflow=delivery');
  await expect(page.getByRole('rowheader')).toHaveText(['W-3 Add a farewell']);
  await expect(page.getByLabel('Workflow').getByRole('option')).toHaveText(['All Workflows', 'audit', 'delivery']);
  await page.getByLabel('Workflow').selectOption('All Workflows');

  await page.getByLabel('State').selectOption('Not started');
  await expect(page).toHaveURL('/?state=not_started');
  await expect(page.getByRole('rowheader')).toHaveText(['W-1 Add a logo']);
});

test('a Human Handoff and a failed CI have their names', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/');
  await page.getByLabel('State').selectOption('Human Handoff');

  const row = page.getByRole('row', { name: 'W-0' });
  await expect(row.getByRole('cell', { name: 'Human Handoff' })).toBeVisible();
  await expect(row.getByRole('cell', { name: 'Failed' })).toBeVisible();
  await expect(page.getByText('Human Handoff: Omnigrex stopped working on it')).toBeVisible();
});

test('the elapsed time counts on', async ({ page }) => {
  await page.clock.install();
  await answer(page, { workItems: workItems() });
  await page.goto('/');

  await expect(page.getByText('2 h 5 min ago')).toBeVisible();
  await page.clock.runFor(120_000);
  await expect(page.getByText('2 h 7 min ago')).toBeVisible();
});

test('the other states and a CI that timed out have their names', async ({ page }) => {
  const finished = (state: WorkItem['state']): WorkItem => ({
    reference: 'W-9',
    title: 'Add a map',
    repository: 'acme/widgets',
    workflow: 'delivery',
    state,
    ci_outcome: 'timed_out',
  });
  await answer(page, { workItems: [finished('completed'), finished('dormant')] });
  for (const [state, label, meaning] of [
    ['completed', 'Completed', 'The Workflow ended with its result.'],
    ['dormant', 'Dormant', 'Reopened after it was closed, and nothing was started since.'],
  ]) {
    await page.goto(`/?state=${state}`);
    const row = page.getByRole('row', { name: 'W-9' });
    await expect(row.getByRole('cell', { name: label })).toBeVisible();
    await expect(row.getByRole('cell', { name: 'Timed out' })).toBeVisible();
    await expect(page.getByText(`${label}: ${meaning}`)).toBeVisible();
  }
});

test('without any active Work Item the page points to the other states', async ({ page }) => {
  await answer(page, {});
  await page.goto('/');

  await expect(page.getByRole('heading', { name: 'No active Work Items' })).toBeVisible();
  await expect(page.getByText('Choose another state to see the other Work Items.')).toBeVisible();
});

test('an empty list says so', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/?state=closed');

  await expect(page.getByRole('status')).toHaveText('No Work Items');
  await expect(page.getByRole('heading', { name: 'No Work Item matches these filters' })).toBeVisible();
  await page.getByRole('button', { name: 'Show all active Work Items' }).click();
  await expect(page.getByRole('rowheader')).toHaveCount(2);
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
  await expect(page.getByRole('rowheader')).toHaveCount(2);
});
