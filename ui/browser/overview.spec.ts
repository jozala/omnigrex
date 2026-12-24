import type { WorkItem } from '../src/api/client';
import { answer, expect, test } from './api';

const twoHoursAgo = () => new Date(Date.now() - 125 * 60_000).toISOString();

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
  },
  { reference: 'W-2', title: 'Look at the docs', repository: 'acme/gadgets', workflow: 'audit', state: 'idle' },
  { reference: 'W-1', title: 'Add a logo', repository: 'acme/widgets', state: 'not_started' },
];

test('the overview lists the active Work Items', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/');

  await expect(page.getByText('Signed in as Ann Nowak')).toBeVisible();
  await expect(page.getByRole('status')).toContainText('2 Work Items');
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

  await page.reload();
  await expect(page.getByLabel('Repository')).toHaveValue('acme/gadgets');
  await expect(page.getByRole('rowheader')).toHaveText(['W-2 Look at the docs']);

  await page.goBack();
  await expect(page.getByRole('rowheader')).toHaveCount(2);

  await page.getByLabel('State').selectOption('Not started');
  await expect(page).toHaveURL('/?state=not_started');
  await expect(page.getByRole('rowheader')).toHaveText(['W-1 Add a logo']);
});

test('an empty list says so', async ({ page }) => {
  await answer(page, { workItems: workItems() });
  await page.goto('/?state=closed');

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
