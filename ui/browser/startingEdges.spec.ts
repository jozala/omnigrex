import { answer, expect, type Schemas, test } from './api';

// What a person meets on the way to starting work when something is missing (M9 slice U5).

const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const greeting: Schemas['WorkItemPage'] = {
  work_item: { reference: 'W-5', title: 'Add a greeting', repository: 'acme/widgets', state: 'not_started' },
  description: 'Greet new contributors.',
  timeline: [],
  plan_revisions: [],
};

test('a Work Item can be created while the Workflows cannot be read, and another repository has its own', async ({
  page,
}) => {
  const writes = await answer(page, {
    repositories: { repositories: [{ name: 'acme/gadgets' }, { name: 'acme/widgets' }] },
    workflows: { 'acme/widgets': ['delivery'] },
    pages: [greeting],
    writes: { '/api/work-items': () => ({ accepted: true, by: ann, reference: 'W-5' }) },
  });
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/gadgets');
  await expect(page.getByRole('alert')).toContainText('There is no such repository.');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  // A double click creates one.
  await page.getByRole('button', { name: 'Create Work Item' }).dblclick();
  await expect(page).toHaveURL('/work-items/W-5');
  expect(writes.map(({ body }) => body)).toEqual([
    { repository: 'acme/gadgets', title: 'Add a greeting', description: '' },
  ]);
});

test('without a repository nothing can be created', async ({ page }) => {
  await answer(page, {});
  await page.goto('/work-items/new');
  await expect(page.getByText('Omnigrex is not installed on any repository yet.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create Work Item' })).toHaveCount(0);
});

test('Workflows that Omnigrex cannot run are not offered, and the reason shows', async ({ page }) => {
  await answer(page, { repositories: { repositories: [{ name: 'acme/widgets' }] }, pages: [greeting] });
  const unreadable = 'delivery.yaml has no stages.';
  await page.route(/\/workflows(\?.*)?$/, (route) => route.fulfill({ json: { workflows: [], unreadable } }));
  await page.goto('/work-items/W-5');
  await expect(page.getByText(unreadable)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await expect(page.getByText(unreadable)).toBeVisible();
});

test('an edit that is cancelled changes nothing', async ({ page }) => {
  const writes = await answer(page, { pages: [greeting] });
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  await page.getByRole('textbox', { name: 'Title' }).fill('Say hello');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByText('Greet new contributors.')).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Add a greeting');
  expect(writes).toEqual([]);
});
