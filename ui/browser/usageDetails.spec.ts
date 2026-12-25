import type { Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';

// What the acceptance tests of M9 slice U7 in usage.spec.ts leave open.

const desktop = { width: 1280, height: 900 };
const phone = { width: 390, height: 844 };

const counted = (model: string, first: number, cost?: string): Schemas['ModelUsage'] => ({
  model,
  input_tokens: first,
  output_tokens: first + 1,
  cache_read_tokens: first + 2,
  cache_write_tokens: first + 3,
  ...(cost && { cost }),
});
const only = ({ model, ...used }: Schemas['ModelUsage']): Schemas['Usage'] => ({
  ...used,
  models: [{ model, ...used }],
});

const priced = counted('openai/gpt-6.1-sol', 100, '4.2');
const mixed: Schemas['Usage'] = {
  ...only(counted('', 500, '4.2')),
  models: [priced, counted('local/small', 200), counted('local/tiny', 200)],
};
const without = '$4.20 without local/small, local/tiny (no price)';

const workItem: Schemas['WorkItem'] = {
  reference: 'W-1',
  title: 'Add the greeting',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'idle',
  usage: mixed,
};

const everything = {
  workItems: [workItem],
  pages: [
    { work_item: workItem, timeline: [], plan_revisions: [], stage_usage: [{ stage: 'develop', usage: only(priced) }] },
  ],
  usage: [
    {
      repository: 'acme/widgets',
      usage: mixed,
      work_items: [{ reference: 'W-1', title: 'Add the greeting', usage: only(priced) }],
    },
  ],
};

/**
 * What the row whose header names what tells, each value under what a person reads: the header of its column, or in the
 * cards of a phone the label beside it.
 */
async function told(page: Page, what: string, inCards: boolean): Promise<Record<string, string>> {
  const row = page.getByRole('row').filter({ has: page.getByRole('rowheader', { name: what }) });
  await expect(row).toBeVisible();
  return row.evaluate((element, inCards) => {
    const headers = [...(element.closest('table')?.querySelectorAll('thead th') ?? [])];
    return Object.fromEntries(
      [...element.children].flatMap((cell, index) => {
        const label = inCards
          ? getComputedStyle(cell, '::before').content.replaceAll('"', '')
          : (headers[index]?.textContent ?? '');
        return cell.matches('td') ? [[label, cell.textContent ?? '']] : [];
      }),
    );
  }, inCards);
}

const figures = (first: number, cost: string) => ({
  'Estimated cost': cost,
  'Input tokens': `${first}`,
  'Output tokens': `${first + 1}`,
  'Cache reads': `${first + 2}`,
  'Cache writes': `${first + 3}`,
});

for (const [size, viewport] of Object.entries({ desktop, phone })) {
  test(`each number stands under its name, and a model without a price is named, on a ${size}`, async ({ page }) => {
    const inCards = viewport === phone;
    await page.setViewportSize(viewport);
    await answer(page, everything);

    await page.goto('/usage');
    expect(await told(page, 'acme/widgets', inCards)).toEqual(figures(500, without));
    expect(await told(page, 'W-1', inCards)).toEqual({ Repository: 'acme/widgets', ...figures(100, '$4.20') });

    await page.goto('/work-items/W-1');
    expect(await told(page, 'develop', inCards)).toEqual(figures(100, '$4.20'));
    expect(await told(page, 'In all', inCards)).toEqual(figures(500, without));

    await page.goto('/');
    expect((await told(page, 'W-1', inCards))['Estimated cost']).toBe(without);
  });
}

test('the cost is said to be an estimate at list prices and not what is paid', async ({ page }) => {
  const meaning = 'The cost is an estimate at list prices, and not what is paid with a subscription.';
  await answer(page, everything);
  await page.goto('/usage');
  await expect(page.getByText(meaning)).toHaveCount(1);
  await page.goto('/work-items/W-1');
  await expect(page.getByRole('region', { name: 'Usage' }).getByText(meaning)).toHaveCount(1);
});

test('usage that cannot be read is a failure and not no usage', async ({ page }) => {
  await answer(page, {});
  await page.route('**/api/usage', (route) =>
    route.fulfill({ status: 500, json: { error: 'Omnigrex could not read the usage. Try again.' } }),
  );
  await page.goto('/usage');
  await expect(page.getByRole('alert')).toContainText('Omnigrex could not read the usage.');
  await expect(page.getByRole('main')).not.toContainText(/no usage/i);

  await answer(page, everything);
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('rowheader', { name: 'acme/widgets' })).toBeVisible();
});
