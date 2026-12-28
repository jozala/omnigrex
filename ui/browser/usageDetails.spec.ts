import type { Locator, Page } from '@playwright/test';
import { answer, expect, expectTables, type Schemas, test } from './api';
import { navigation, openMenu } from './appShell';
import { linesSeen, placesOf, withoutRoles } from './reading';

// What the acceptance tests of M9 slice U7 in usage.spec.ts leave open.

const desktop = { width: 1440, height: 900 };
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

/** On how many lines the text of locator stands. */
const linesOf = (locator: Locator) =>
  locator.evaluate((element) => {
    const range = document.createRange();
    range.selectNodeContents(element);
    return new Set([...range.getClientRects()].map(({ top }) => top)).size;
  });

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

    const shown = inCards ? 'cards' : 'tables';
    await page.goto('/usage');
    await page.getByRole('button', { name: 'Show token counts' }).click();
    await expectTables(page, shown);
    expect(await told(page, 'acme/widgets', inCards)).toEqual(figures(500, without));
    expect(await told(page, 'W-1', inCards)).toEqual({ Repository: 'acme/widgets', ...figures(100, '$4.20') });

    await page.goto('/work-items/W-1');
    await page.getByRole('region', { name: 'Usage' }).locator('summary').click();
    // The side column is narrow on every screen.
    await expectTables(page, 'cards');
    expect(await told(page, 'develop', true)).toEqual(figures(100, '$4.20'));
    expect(await told(page, 'In all', true)).toEqual(figures(500, without));
  });
}

test('usage is a table for a screen reader in every browser, however it is laid out', async ({ page }) => {
  await answer(page, everything);
  for (const viewport of [desktop, phone]) {
    await page.setViewportSize(viewport);
    await page.goto('/usage');
    await expectTables(page, 'cards');
    expect(await withoutRoles(page)).toEqual([]);
    await page.getByRole('button', { name: 'Show token counts' }).click();
    expect(await withoutRoles(page)).toEqual([]);
    await page.goto('/work-items/W-1');
    await page.getByRole('region', { name: 'Usage' }).locator('summary').click();
    await expectTables(page, 'cards');
    expect(await withoutRoles(page)).toEqual([]);
  }
});

test('on a phone a repository stands whole right below the title, also beside a cost of many lines', async ({
  page,
}) => {
  const repository = 'acme/documentation';
  const work_items = [{ reference: 'W-1', title: 'Add the greeting', usage: mixed }];
  await answer(page, { usage: [{ repository, usage: mixed, work_items }] });
  for (const width of [320, 340, 350, 360, 375, 390, 430]) {
    await page.setViewportSize({ ...phone, width });
    await page.goto('/usage');
    const row = page.getByRole('row').filter({ has: page.getByRole('rowheader', { name: 'W-1' }) });
    await expect(row).toBeVisible();
    const [title] = await placesOf(row.getByRole('rowheader'));
    const [below] = await placesOf(row.getByText(repository));
    const gap = (below?.top ?? Number.NaN) - (title?.bottom ?? Number.NaN);
    expect(Math.abs(gap), `between title and repository at ${width}`).toBeLessThanOrEqual(2);
    for (const name of await page.getByText(repository).all()) {
      expect(await linesOf(name), `the lines of "${repository}" at ${width}`).toBe(1);
    }
  }
});

test('nothing in the list runs over a cost or its card, however long a word or a cost is', async ({ page }) => {
  test.slow();
  const model = 'local/a-small-model-with-a-long-name-2026-12-25';
  const large = { ...mixed, cost: '1234567.8', models: [{ ...priced, cost: '1234567.8' }, counted(model, 200)] };
  const titles = [
    'Fix a typo',
    'Document OMNIGREX_AGENT_TURN_CONCURRENCY_LIMIT',
    'Fix TestCoordinatorRepeatsInterruptedPublicationOnce',
    `Look at https://docs.example/${'a_long_path/'.repeat(8)}index.html`,
  ];
  const usages = [only(priced), large, mixed];
  await answer(page, {
    usage: ['some-organisation/documentation_and_websites', 'acme/docs'].map((repository, first) => ({
      repository,
      usage: large,
      work_items: titles.flatMap((title, second) =>
        usages.map((usage, third) => ({ reference: `W-${first}${second}${third}`, title, usage })),
      ),
    })),
  });
  await page.goto('/usage');
  await expect(page.getByRole('row').filter({ hasText: 'W-132' })).toBeVisible();
  for (const size of ['16px', '24px']) {
    for (let width = 320; width <= 1440; width += 30) {
      await page.setViewportSize({ width, height: 900 });
      const found = await page.evaluate((size) => {
        document.documentElement.style.fontSize = size;
        const textsOf = (cell: Element) => {
          const rects: DOMRect[] = [];
          const nodes = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
          for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
            const range = document.createRange();
            range.selectNode(node);
            rects.push(...range.getClientRects());
          }
          return rects;
        };
        const wrong = [...document.querySelectorAll('main tbody tr')].flatMap((row) => {
          const card = row.getBoundingClientRect();
          const cells = [...row.children].map(textsOf);
          const cost = cells.pop() ?? [];
          const beyond = [...cells.flat(), ...cost].some(({ left, right }) => left < card.left || right > card.right);
          const over = cells
            .flat()
            .some((text) =>
              cost.some(
                (one) =>
                  text.left < one.right - 0.5 &&
                  one.left < text.right - 0.5 &&
                  text.top < one.bottom - 4 &&
                  one.top < text.bottom - 4,
              ),
            );
          return beyond || over ? [`${row.textContent} ${beyond ? 'leaves its card' : 'runs over the cost'}`] : [];
        });
        return { wrong, wider: document.documentElement.scrollWidth - document.documentElement.clientWidth };
      }, size);
      expect(found, `at ${width} with a font of ${size}`).toEqual({ wrong: [], wider: 0 });
    }
  }
});

test('in the table a repository stands whole beside a cost with a long text', async ({ page }) => {
  const repository = 'acme/documentation';
  const usage = { ...mixed, models: [priced, counted('local/a-small-model-with-a-long-name', 200)] };
  const title = 'Ask before closing a Work Item with active work in the UI';
  await answer(page, { usage: [{ repository, usage, work_items: [{ reference: 'W-1', title, usage }] }] });
  await page.goto('/usage');
  await page.getByRole('button', { name: 'Show token counts' }).click();
  // The first one is near the narrowest window with a table.
  for (const width of [1340, 1440]) {
    await page.setViewportSize({ width, height: 900 });
    await expectTables(page, 'tables');
    const names = page.getByText(repository);
    await expect(names).toHaveCount(2);
    for (const [index, name] of (await names.all()).entries()) {
      expect(await linesOf(name), `the lines of name ${index} at ${width}`).toBe(1);
    }
  }
});

test('when no model has a price, the total names each of them once and leaves nothing out', async ({ page }) => {
  const usage: Schemas['Usage'] = { ...mixed, models: mixed.models.slice(1) };
  delete usage.cost;
  await answer(page, { usage: [{ repository: 'acme/widgets', usage, work_items: [] }] });
  await page.goto('/usage');
  const total = page.getByRole('region', { name: 'Total estimated cost' });
  await expect(total).toContainText('No price');
  const seen = (await linesSeen(total)).join(' ');
  expect(seen).not.toContain('not include');
  for (const model of ['local/small', 'local/tiny']) {
    expect(seen.split(model)).toHaveLength(2);
  }
});

test('the usage stands after the plans and before the actions, and has its place in the navigation', async ({
  page,
}) => {
  await page.setViewportSize(phone);
  const at = '2026-12-25T10:00:00Z';
  await answer(page, {
    pages: [
      {
        work_item: { ...workItem, state: 'waiting_for_input' },
        timeline: [
          {
            kind: 'question_round',
            at,
            reference: 'R1',
            open: true,
            author: { kind: 'agent', name: 'developer' },
            questions: [{ id: 'Q1', text: 'In which language?' }],
          },
        ],
        plan_revisions: [{ reference: 'P1', written_at: at, published: false }],
        stage_usage: [{ stage: 'develop', usage: only(priced) }],
      },
    ],
    actions: { 'W-1': { actions: [], review_commit: 'a'.repeat(40) } },
  });
  await page.goto('/work-items/W-1');
  await expect(page.getByRole('button', { name: 'Give a Review' })).toBeVisible();
  const headings = await page.getByRole('heading', { level: 2 }).allTextContents();
  const timeline = headings.indexOf('Timeline');
  expect(headings.slice(timeline)).toEqual(['Timeline', 'Write', 'Details', 'Plan revisions', 'Usage', 'Actions']);
  await expect(page.getByRole('button', { name: 'Send answers' })).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(
    0,
  );

  await openMenu(page);
  const links = navigation(page).getByRole('link');
  await expect(links).toHaveText(['New Work Item', 'Home', 'Usage']);
  await links.last().click();
  await expect(page).toHaveURL('/usage');
  await openMenu(page);
  await expect(links.last()).toHaveAttribute('aria-current', 'page');
  await expect(navigation(page).locator('[aria-current]')).toHaveCount(1);
});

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
