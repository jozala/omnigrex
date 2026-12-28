import type { Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';

// M9 slice U7, usage and cost (UI-Q23, Q34, Q42; M9 plan section 2.6): the scenario work-item-cost-sums-its-turns as a
// person sees it. The scenarios of internal/scenario/configurabletarget cover the sums that the API answers.
// The page of a Work Item has a region "Usage" with a table whose rows are the Stages. The page "Usage" has the
// repositories and the Work Items as rows of tables. Counts are shown in full, with or without a separator.

type Usage = Schemas['Usage'];
type Counts = [input: number, output: number, cacheRead?: number, cacheWrite?: number];

const counted = ([input, output, cacheRead = 0, cacheWrite = 0]: Counts) => ({
  input_tokens: input,
  output_tokens: output,
  cache_read_tokens: cacheRead,
  cache_write_tokens: cacheWrite,
});

/** The usage of one model, without a price unless it has a cost. */
const usageOf = (model: string, counts: Counts, cost?: string): Usage => ({
  ...counted(counts),
  ...(cost && { cost }),
  models: [{ model, ...counted(counts), ...(cost && { cost }) }],
});

const sol = 'openai/gpt-6.1-sol';
const local = 'local/small';
const developed = usageOf(sol, [21_300, 4_365, 90_100], '4.150426999999999997');
const reviewed = usageOf(sol, [800, 60], '0.05');
const greeting = usageOf(sol, [22_100, 4_425, 90_100], '4.200426999999999997');
const unpriced = usageOf(local, [7_400, 1_230]);
const tiny = usageOf(sol, [310, 20], '0.0004');

const workItem = (reference: string, title: string, usage?: Usage): Schemas['WorkItem'] => ({
  reference,
  title,
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'idle',
  ...(usage && { usage }),
});

const pageOf = (item: Schemas['WorkItem'], stages: Record<string, Usage> = {}): Schemas['WorkItemPage'] => ({
  work_item: item,
  timeline: [],
  plan_revisions: [],
  stage_usage: Object.entries(stages).map(([stage, usage]) => ({ stage, usage })),
});

const noPrice = /no price/i;

/** The row whose header names what. */
const rowOf = (page: Page, what: string) =>
  page.getByRole('row').filter({ has: page.getByRole('rowheader', { name: what }) });

/** The estimated cost of what, without the tokens beside it. */
const costOf = (page: Page, what: string) => rowOf(page, what).locator('[data-label="Estimated cost"]');

test('the page of a Work Item rounds no cost to nothing, and tells none when nothing was reported', async ({
  page,
}) => {
  await answer(page, {
    pages: [pageOf(workItem('W-3', 'Fix a typo', tiny), { develop: tiny }), pageOf(workItem('W-4', 'Add a logo'))],
  });
  await page.goto('/work-items/W-3');
  await page.getByRole('region', { name: 'Usage' }).locator('summary').click();
  await expect(costOf(page, 'In all')).toHaveText('< $0.01');

  // Nothing was reported, which is neither a cost of zero nor a missing price.
  await page.goto('/work-items/W-4');
  await expect(page.getByRole('heading', { name: 'Add a logo' })).toBeVisible();
  await expect(page.getByRole('main')).not.toContainText('$');
  await expect(page.getByRole('main')).not.toContainText(noPrice);
});

test('the page of a Work Item tells its usage and that of each Stage', async ({ page }) => {
  await answer(page, {
    pages: [pageOf(workItem('W-1', 'Add the greeting', greeting), { develop: developed, review: reviewed })],
  });
  await page.goto('/work-items/W-1');

  const usage = page.getByRole('region', { name: 'Usage' });
  await expect(usage).toContainText(/estimate/i);
  await expect(usage).toContainText('$4.20');
  await usage.locator('summary').click();
  await expect(usage).toContainText(/22,?100/);
  await expect(usage).toContainText(/4,?425/);
  for (const [stage, seen] of [
    ['develop', ['$4.15', /21,?300/, /4,?365/, /90,?100/]],
    ['review', ['$0.05', '800', '60']],
  ] as const) {
    for (const text of seen) {
      await expect(rowOf(page, stage)).toContainText(text);
    }
  }
});

test('a model without a price has tokens and no cost', async ({ page }) => {
  await answer(page, {
    pages: [pageOf(workItem('W-2', 'Look at the docs', unpriced), { look: unpriced })],
  });
  await page.goto('/work-items/W-2');

  const usage = page.getByRole('region', { name: 'Usage' });
  await expect(usage).toContainText(/7,?400/);
  await expect(usage).toContainText(/1,?230/);
  await expect(usage).toContainText(noPrice);
  await expect(usage).not.toContainText('$');
});

test('the page "Usage" lists cost and tokens by repository and Work Item', async ({ page }) => {
  await answer(page, {
    pages: [pageOf(workItem('W-1', 'Add the greeting', greeting), { develop: developed, review: reviewed })],
    usage: [
      {
        repository: 'acme/widgets',
        // The cost is that of the model with a price alone.
        usage: {
          ...counted([29_500, 5_655, 90_100]),
          cost: '4.200426999999999997',
          models: [...greeting.models, ...unpriced.models],
        },
        work_items: [
          { reference: 'W-1', title: 'Add the greeting', usage: greeting },
          { reference: 'W-2', title: 'Look at the docs', usage: unpriced },
        ],
      },
      {
        repository: 'acme/gadgets',
        usage: tiny,
        work_items: [{ reference: 'W-3', title: 'Fix a typo', usage: tiny }],
      },
    ],
  });
  await page.goto('/');
  const link = page.getByRole('link', { name: 'Usage' });
  await expect(link).toBeVisible();
  await link.click();

  await expect(page).toHaveURL('/usage');
  await expect(page).toHaveTitle('Usage - Omnigrex');
  await expect(page.getByRole('heading', { name: 'Usage', level: 1 })).toBeVisible();
  await expect(page.getByRole('main')).toContainText(/estimate/i);
  // The cost is there at once, and the tokens on request.
  for (const [what, cost] of [
    ['acme/widgets', '$4.20'],
    ['W-1', '$4.20'],
    ['W-2', 'No price'],
    ['acme/gadgets', '< $0.01'],
    ['W-3', '< $0.01'],
  ] as const) {
    await expect(costOf(page, what)).toContainText(cost);
  }
  await page.getByRole('button', { name: 'Show token counts' }).click();
  for (const [what, seen] of [
    ['acme/widgets', ['$4.20', /29,?500/, /5,?655/, noPrice]],
    ['W-1', ['Add the greeting', '$4.20', /22,?100/, /4,?425/, /90,?100/]],
    ['W-2', ['Look at the docs', noPrice, /7,?400/, /1,?230/]],
    ['acme/gadgets', ['310', '20']],
    ['W-3', ['Fix a typo', '310', '20']],
  ] as const) {
    for (const text of seen) {
      await expect(rowOf(page, what)).toContainText(text);
    }
  }
  await expect(rowOf(page, 'W-2')).not.toContainText('$');
  // It cost something, so the page does not round it to nothing.
  for (const what of ['acme/gadgets', 'W-3']) {
    await expect(costOf(page, what)).toHaveText('< $0.01');
  }

  await page.getByRole('link', { name: 'Add the greeting' }).click();
  await expect(page).toHaveURL('/work-items/W-1');
});

test('without any usage the page "Usage" says so', async ({ page }) => {
  await answer(page, {});
  await page.goto('/usage');

  await expect(page.getByRole('heading', { name: 'Usage', level: 1 })).toBeVisible();
  await expect(page.getByRole('main')).toContainText(/no usage/i);
  await expect(page.getByRole('main')).not.toContainText('$');
});
