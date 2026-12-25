import { answer, expect, type Schemas } from './api';
import { readsOf, test } from './events';

// What the page does when the event stream or a read does not work (M9 slice U6), and what an update leaves alone, beyond
// live.spec.ts.

const at = '2026-12-20T09:00:00Z';
const greeting: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'running',
  active_stage: 'develop',
};
const pageOf = (item: Schemas['WorkItem'], timeline: Schemas['TimelineEntry'][] = []): Schemas['WorkItemPage'] => ({
  work_item: item,
  timeline,
  plan_revisions: [],
});

for (const status of [401, 403]) {
  test(`a refused stream with ${status} causes few requests, and alarms nobody`, async ({ page }) => {
    await answer(page, { pages: [pageOf(greeting)] });
    let asked = 0;
    await page.route('**/api/events', (route) => {
      asked++;
      return route.fulfill({ status, json: { error: 'No.' } satisfies Schemas['Error'] });
    });
    const reads = readsOf(page);
    await page.goto('/work-items/W-3');
    await expect(page.getByRole('main')).toContainText('Add a farewell');
    await reads.forget();
    await page.waitForTimeout(6000);
    expect(asked).toBeGreaterThan(1);
    expect(asked).toBeLessThanOrEqual(6);
    expect(reads.all()).toEqual([]);
    await expect(page.getByRole('alert')).toHaveCount(0);
  });
}

test('a page that is not current for long says so quietly, until it is', async ({ page, events }) => {
  await page.clock.install();
  events.answers('with an error');
  await answer(page, { workItems: [greeting] });
  await page.goto('/');
  await expect(page.getByRole('row', { name: 'W-3' })).toBeVisible();
  const behind = page.getByText('This page does not update by itself now.');
  await page.clock.runFor(20_000);
  await expect(behind).toHaveCount(0);
  await page.clock.runFor(15_000);
  await expect(behind).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  events.answers('at once');
  await page.clock.runFor(60_000);
  await expect(behind).toHaveCount(0);
});

test('an update that fails leaves what there is, and comes later', async ({ page, events }) => {
  await answer(page, { inbox: [{ work_item: greeting, needed: [] }] });
  await page.goto('/inbox');
  await expect(page.getByText('Add a farewell')).toBeVisible();
  await expect.poll(events.open).toBe(1);
  let failed = 0;
  await page.route('**/api/inbox*', (route) => {
    failed++;
    return route.fulfill({ status: 500, json: { error: 'Omnigrex could not read the inbox.' } });
  });
  events.changed('W-3');
  await expect.poll(() => failed).toBeGreaterThan(0);
  await page.waitForTimeout(1500);
  expect(failed).toBeLessThanOrEqual(4);
  await expect(page.getByText('Add a farewell')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
  await answer(page, { inbox: [{ work_item: { ...greeting, title: 'Add a goodbye' }, needed: [] }] });
  await expect(page.getByText('Add a goodbye')).toBeVisible({ timeout: 15_000 });
});

test('a tab that is shown again without a stream reads once', async ({ page, events }) => {
  await answer(page, { workItems: [greeting] });
  const reads = readsOf(page);
  await page.goto('/');
  await expect.poll(events.open).toBe(1);
  await reads.forget();
  const show = (state: string) =>
    page.evaluate((now) => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => now });
      document.dispatchEvent(new Event('visibilitychange'));
    }, state);
  await show('hidden');
  await expect.poll(events.open).toBe(0);
  events.answers('later');
  await answer(page, { workItems: [{ ...greeting, title: 'Add a goodbye' }] });
  await show('visible');
  await expect(page.getByRole('row', { name: 'W-3' })).toContainText('Add a goodbye');
  expect(reads.of('/api/work-items')).toBe(1);
});

test('the line about a question leads to it', async ({ page }) => {
  const round = (reference: string, open?: boolean): Schemas['TimelineEntry'] => ({
    kind: 'question_round',
    at,
    author: { kind: 'agent', name: 'developer' },
    reference,
    open,
    questions: [{ id: 'q', text: `What about ${reference}?` }],
  });
  await answer(page, {
    pages: [pageOf({ ...greeting, state: 'waiting_for_input' }, [round('R1'), round('R2', true)])],
  });
  await page.goto('/work-items/W-3');
  await page.getByRole('link', { name: 'Answer R2' }).click();
  await expect(page).toHaveURL(/#R2$/);
  await expect(page.locator('#R2')).toBeInViewport();
});

test('a person writes on when somebody else takes the action away', async ({ page, events }) => {
  const actions: Schemas['Action'][] = [
    { kind: 'declared', name: 'polish', input: 'optional', admissible: true, key: 'polish-1' },
    { kind: 'close', admissible: true, key: 'close-1' },
  ];
  await answer(page, { pages: [pageOf(greeting)], actions: { 'W-3': { actions } } });
  await page.goto('/work-items/W-3');
  await expect.poll(events.open).toBe(1);
  const text = page.getByRole('textbox', { name: /polish/ });
  await text.fill('Mind the commas.');
  await text.evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(2, 7));
  await answer(page, {
    pages: [pageOf({ ...greeting, state: 'closed', active_stage: undefined })],
    actions: { 'W-3': { actions: [{ kind: 'reopen', admissible: true, key: 'reopen-1' }] } },
  });
  events.changed('W-3');
  await expect(page.getByRole('button', { name: 'Reopen' })).toBeVisible();
  await expect(text).toBeFocused();
  await expect(text).toHaveValue('Mind the commas.');
  expect(await text.evaluate((field: HTMLTextAreaElement) => [field.selectionStart, field.selectionEnd])).toEqual([
    2, 7,
  ]);
});

const used = (input: number): Schemas['Usage'] => {
  const tokens = { input_tokens: input, output_tokens: 1, cache_read_tokens: 0, cache_write_tokens: 0, cost: '0.5' };
  return { ...tokens, models: [{ model: 'openai/gpt-6.1-sol', ...tokens }] };
};
const usageOf = (input: number): Schemas['RepositoryUsage'][] => [
  {
    repository: 'acme/widgets',
    usage: used(input),
    work_items: [{ reference: 'W-3', title: 'Add a farewell', usage: used(input) }],
  },
];

test('the usage follows many calls with one read in 30 seconds, and at once when it is shown again', async ({
  page,
  events,
}) => {
  await page.clock.install();
  await answer(page, { usage: usageOf(100) });
  const reads = readsOf(page);
  await page.goto('/usage');
  const row = page.getByRole('row').filter({ hasText: 'W-3' });
  await expect(row).toContainText('100');
  await expect.poll(events.open).toBe(1);
  await page.clock.runFor(31_000);
  await reads.forget();

  for (let second = 1; second <= 60; second++) {
    await answer(page, { usage: usageOf(1000 + second) });
    events.changed('W-3');
    await page.clock.runFor(1000);
  }
  await page.clock.runFor(31_000);
  // The last call is there, too.
  await expect(row).toContainText('1,060');
  expect(reads.of('/api/usage')).toBeGreaterThanOrEqual(2);
  expect(reads.of('/api/usage')).toBeLessThanOrEqual(4);

  const show = (state: string) =>
    page.evaluate((now) => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => now });
      document.dispatchEvent(new Event('visibilitychange'));
    }, state);
  await show('hidden');
  await expect.poll(events.open).toBe(0);
  await answer(page, { usage: usageOf(2000) });
  await show('visible');
  await page.clock.runFor(5000);
  await expect(row).toContainText('2,000');
});

test('on a phone the activity and the cost are both in the card of the Work Item', async ({ page, events }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  events.runs({
    work_item: 'W-3',
    stage: 'develop',
    tool: { name: 'publish_changes', status: 'running' },
    steps_used: 1234,
    step_limit: 2000,
  });
  await answer(page, { workItems: [{ ...greeting, usage: used(100) }] });
  await page.goto('/');
  const row = page.getByRole('row').filter({ hasText: 'W-3' });
  await expect(row).toContainText('publish_changes running');
  await expect(row).toContainText('1234 of 2000 steps');
  await expect(row.getByText('$0.50')).toBeVisible();
  const column = async (text: string) => (await row.getByText(text).first().boundingBox())?.x;
  expect(await column('publish_changes')).toBe(await column('$0.50'));
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('the activity stays on its lines beside the cost, and the table within the page', async ({ page, events }) => {
  events.runs({
    work_item: 'W-3',
    stage: 'develop',
    tool: { name: 'bash', status: 'running' },
    steps_used: 17,
    step_limit: 40,
  });
  const unpriced = { input_tokens: 7, output_tokens: 1, cache_read_tokens: 0, cache_write_tokens: 0 };
  const partly = { ...used(100), models: [...used(100).models, { model: 'local/small', ...unpriced }] };
  const title = 'Say goodbye to first-time contributors when their change is merged';
  const proposal = { name: 'Pull Request #11', url: 'https://code.example/11' };
  await answer(page, {
    workItems: [{ ...greeting, title, change_proposal: proposal, ci_outcome: 'failed', usage: partly }],
  });
  for (const width of [1152, 1280]) {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/');
    for (const text of ['bash running', '17 of 40 steps']) {
      const part = page.getByRole('row').getByText(text);
      await expect(part).toBeVisible();
      expect((await part.boundingBox())?.height).toBeLessThan(30);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
  }
});
