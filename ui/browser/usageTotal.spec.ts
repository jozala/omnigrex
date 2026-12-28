import type { Locator, Page } from '@playwright/test';
import { main } from './acting';
import { answer, expect, type Schemas } from './api';
import { test } from './events';
import { expectFits, linesSeen, sizes, toggleIn } from './reading';

// Slice D6 of the redesign: the page "Usage" (RD-2, RD-13; redesign plan section 3.5). It starts with the total estimated
// cost, then come the repositories, and then the Work Items, and it shows the token counts on request. What it tells of
// a cost stays that of M9 (UI-Q34), which usage.spec.ts and usageDetails.spec.ts cover, too.

type Usage = Schemas['Usage'];

/** The usage of the models, each with its cost if it has a price. The four counts are first and the three after it. */
function usageOf(first: number, cost: string | undefined, models: Record<string, string | undefined>): Usage {
  const tokens = {
    input_tokens: first,
    output_tokens: first + 1,
    cache_read_tokens: first + 2,
    cache_write_tokens: first + 3,
  };
  return {
    ...tokens,
    ...(cost && { cost }),
    models: Object.entries(models).map(([model, cost]) => ({ model, ...tokens, ...(cost && { cost }) })),
  };
}

const sol = 'openai/gpt-6.1-sol';
const local = 'local/small';
/** One repository for each cost, which has one Work Item that used all of it. */
const costing = (...costs: (string | undefined)[]): Schemas['RepositoryUsage'][] =>
  costs.map((cost, index) => {
    const usage = usageOf(1000 * (index + 1), cost, { [cost ? sol : local]: cost });
    return {
      repository: `acme/repository-${index + 1}`,
      usage,
      work_items: [{ reference: `W-${index + 1}`, title: `Task ${index + 1}`, usage }],
    };
  });

const greeting = usageOf(22_100, '4.200426999999999997', { [sol]: '4.200426999999999997' });
const names = usageOf(7400, undefined, { [local]: undefined });
const usage: Schemas['RepositoryUsage'][] = [
  {
    repository: 'acme/widgets',
    usage: usageOf(29_500, '4.200426999999999997', { [sol]: '4.200426999999999997', [local]: undefined }),
    work_items: [
      { reference: 'W-1', title: 'Add the greeting', usage: greeting },
      { reference: 'W-2', title: 'Look at the names', usage: names },
    ],
  },
  {
    repository: 'acme/gadgets',
    usage: usageOf(310, '0.0004', { [sol]: '0.0004', [local]: undefined }),
    work_items: [{ reference: 'W-3', title: 'Fix a typo', usage: usageOf(310, '0.0004', { [sol]: '0.0004' }) }],
  },
  ...costing('10.1').map((one) => ({ ...one, repository: 'acme/guides', work_items: [] })),
];

/** The lines that a person sees before the repositories, among the repositories, and among the Work Items. */
async function partsOf(page: Page): Promise<{ total: string; repositories: string; workItems: string }> {
  const lines = await linesSeen(main(page));
  const [repositories, workItems] = [/^Repositories\b/, /^Work Items\b/].map((name) =>
    lines.findIndex((line) => name.test(line)),
  ) as [number, number];
  expect(repositories, 'the line of the heading "Repositories"').toBeGreaterThan(0);
  expect(workItems, 'the line of the heading "Work Items"').toBeGreaterThan(repositories);
  const join = (from: number, to?: number) => lines.slice(from, to).join(' ');
  return { total: join(0, repositories), repositories: join(repositories, workItems), workItems: join(workItems) };
}

/** Waits until the page has its usage, and returns what stands before the repositories. */
async function totalOf(page: Page): Promise<string> {
  await expect(main(page).getByRole('heading', { name: 'Repositories' })).toBeVisible();
  return (await partsOf(page)).total;
}

/** What shows and hides the token counts, of which the page can have one for all or one for each part. */
const switches = (page: Page) =>
  toggleIn(main(page))
    .filter({ hasText: /token/i })
    .or(main(page).getByRole('checkbox', { name: /token/i }))
    .or(main(page).getByRole('switch', { name: /token/i }));

const isOn = (control: Locator) =>
  control.evaluate(
    (element) =>
      element.getAttribute('aria-expanded') === 'true' ||
      element.getAttribute('aria-checked') === 'true' ||
      (element instanceof HTMLInputElement && element.checked) ||
      (element.matches('summary') && element.parentElement?.hasAttribute('open')) ||
      false,
  );

/** Uses each control that shows or hides the token counts, in the way of use. */
async function toggle(page: Page, on: boolean, use: (control: Locator) => Promise<void>): Promise<void> {
  await expect(switches(page).first(), 'a control that shows the token counts').toBeVisible();
  for (const control of await switches(page).all()) {
    expect(await isOn(control)).toBe(!on);
    await use(control);
    await expect.poll(() => isOn(control)).toBe(on);
  }
}

const byKeyboard = async (control: Locator) => {
  await control.focus();
  await control.press('Space');
  await expect(control).toBeFocused();
};

/** The counts of usage as the page writes them. */
const countsOf = (used: Usage) =>
  [used.input_tokens, used.output_tokens, used.cache_read_tokens, used.cache_write_tokens].map((count) =>
    count.toLocaleString('en-US'),
  );
const everyCount = [...usage, ...usage.flatMap(({ work_items }) => work_items)].flatMap(({ usage }) => countsOf(usage));
const tokenNames = [/input/i, /output/i, /cache reads?/i, /cache writes?/i];

/** Which names of token counts a person sees in the text of page, or in what its styles write before a value. */
async function namesSeen(page: Page): Promise<RegExp[]> {
  const labels = await main(page).evaluate((element) =>
    [...element.querySelectorAll('*')]
      .filter((one) => one.checkVisibility())
      .map((one) => getComputedStyle(one, '::before').content),
  );
  const text = [...(await linesSeen(main(page))), ...labels].join(' ');
  return tokenNames.filter((name) => name.test(text));
}

for (const [size, viewport] of sizes) {
  test(`usage-shows-total-first, on a ${size}`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await answer(page, { usage });
    await page.goto('/usage');
    const total = await totalOf(page);
    expect(total).toMatch(/total/i);
    // The sum of what the repositories cost, and not of the rounded amounts, which is $14.31.
    expect(total).toContain('$14.30');
    expect(total).toMatch(/estimate/i);
    // Its tokens are in no amount, so the model is named, though it worked in two repositories.
    expect(total.match(/local\/small/g)).toHaveLength(1);
    expect(total).toMatch(/no price/i);

    const { repositories, workItems } = await partsOf(page);
    for (const text of ['acme/widgets', '$4.20', 'acme/gadgets', '< $0.01', 'acme/guides', '$10.10']) {
      expect(repositories).toContain(text);
    }
    for (const text of ['W-1', '$4.20', 'W-2', 'W-3', '< $0.01']) {
      expect(workItems).toContain(text);
    }
    expect(workItems).toMatch(/no price/i);
    for (const name of ['Add the greeting', 'Look at the names']) {
      await expect(main(page).getByRole('link', { name })).toBeVisible();
    }
    await expectFits(page);
    await main(page).getByRole('link', { name: 'Fix a typo' }).click();
    await expect(page).toHaveURL('/work-items/W-3');
  });

  test(`usage-shows-total-first, and the token counts on request, on a ${size}`, async ({ page }) => {
    await page.setViewportSize(viewport);
    await answer(page, { usage });
    await page.goto('/usage');
    await totalOf(page);
    const asked: string[] = [];
    page.on('request', (request) => asked.push(request.url()));
    const seen = async () => (await linesSeen(main(page))).join(' ');
    const expectHidden = async () => {
      const text = await seen();
      expect(everyCount.filter((count) => text.includes(count))).toEqual([]);
      expect(await namesSeen(page)).toEqual([]);
    };
    const missing = async () => {
      const text = await seen();
      return everyCount.filter((count) => !text.includes(count));
    };
    const expectShown = async () => {
      await expect.poll(missing).toEqual([]);
      expect(await namesSeen(page)).toEqual(tokenNames);
      expect(await seen(), 'the cost is still there').toContain('$14.30');
      await expectFits(page);
    };
    await expectHidden();
    await toggle(page, true, (control) => control.click());
    await expectShown();
    await toggle(page, false, byKeyboard);
    await expect.poll(async () => (await missing()).length).toBe(everyCount.length);
    await expectHidden();
    await toggle(page, true, byKeyboard);
    await expectShown();
    await toggle(page, false, (control) => control.click());
    await expect.poll(async () => (await missing()).length).toBe(everyCount.length);
    // They were there already.
    expect(asked).toEqual([]);
  });
}

test('usage-shows-total-first, and an update leaves the token counts as the person left them', async ({
  page,
  events,
}) => {
  await page.clock.install();
  await answer(page, { usage: costing('1') });
  await page.goto('/usage');
  expect(await totalOf(page)).toContain('$1.00');
  await expect.poll(events.open).toBe(1);
  const update = async (...costs: string[]) => {
    await answer(page, { usage: costing(...costs) });
    await events.changed('W-1');
    await page.clock.runFor(31_000);
    await expect.poll(() => totalOf(page)).toContain(`$${costs.reduce((sum, cost) => sum + Number(cost), 0)}.00`);
  };
  const seen = async () => (await linesSeen(main(page))).join(' ');

  await toggle(page, true, byKeyboard);
  const used = switches(page).first();
  await used.focus();
  await update('2', '3');
  await expect(used).toBeFocused();
  for (const control of await switches(page).all()) {
    expect(await isOn(control)).toBe(true);
  }
  // Also those of the repository that came with the update.
  expect(await seen()).toContain('2,001');

  await toggle(page, false, byKeyboard);
  await update('3', '4');
  for (const control of await switches(page).all()) {
    expect(await isOn(control)).toBe(false);
  }
  expect(await seen()).not.toContain('2,001');
});

for (const { what, costs, total, never } of [
  { what: 'is not nothing when it is tiny', costs: ['0.0004', '0.0003'], total: '< $0.01' },
  { what: 'adds up what each repository rounds', costs: ['0.004', '0.004', '0.004'], total: '$0.01', never: '<' },
  { what: 'is rounded from its exact digits, as the only repository is', costs: ['1.005'], total: '$1.01' },
  { what: 'groups its thousands', costs: ['1234.5', '1000'], total: '$2,234.50' },
  { what: 'is no price when no model has one', costs: [undefined, undefined], total: 'No price', never: '$' },
]) {
  test(`usage-shows-total-first: the total ${what}`, async ({ page }) => {
    await answer(page, { usage: costing(...costs) });
    await page.goto('/usage');
    const shown = await totalOf(page);
    expect(shown).toMatch(/total/i);
    expect(shown.toLowerCase()).toContain(total.toLowerCase());
    if (never) {
      expect(shown).not.toContain(never);
    }
  });
}
