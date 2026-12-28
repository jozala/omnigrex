import { answer, expect, type Schemas, test } from './api';
import { navigation, openMenu, phone } from './appShell';

const at = '2026-12-20T09:00:00Z';
const planner: Schemas['Author'] = { kind: 'agent', name: 'planner' };

const planned: Schemas['WorkItemPage'] = {
  work_item: { reference: 'W-1', title: 'Add a logo', repository: 'acme/widgets', workflow: 'plan', state: 'idle' },
  timeline: [
    { kind: 'question_round', at, author: planner, reference: 'R1', questions: [{ id: 'q', text: 'Which colour?' }] },
    {
      kind: 'answer',
      at,
      author: { kind: 'user', name: 'Ann Nowak' },
      reference: 'A1',
      target: 'R1',
      answers: [{ question: 'q', text: 'Blue.' }],
    },
    { kind: 'stage_output', at, author: planner, stage: 'planning', outcome: 'planned', plan_revision: 'P1' },
  ],
  plan_revisions: [{ reference: 'P1', written_at: at, published: true }],
};

test('each page has its title, and a plan leads back to its Work Item', async ({ page }) => {
  await answer(page, { pages: [planned], plans: { P1: '# Colours' } });
  await page.goto('/');
  await expect(page).toHaveTitle('Home - Omnigrex');
  await page.goto('/work-items/W-1');
  await expect(page).toHaveTitle('W-1 Add a logo - Omnigrex');

  await page.getByRole('article').getByRole('link', { name: 'plan P1' }).click();
  await expect(page).toHaveURL('/work-items/W-1?plan=P1');
  await expect(page).toHaveTitle('Plan P1 of W-1 - Omnigrex');
  await expect(page.getByRole('heading', { name: 'Colours', level: 2 })).toBeVisible();

  await page.getByRole('main').getByRole('link', { name: 'W-1', exact: true }).click();
  await expect(page).toHaveURL('/work-items/W-1#plan-revisions');
  const way = page.getByRole('navigation', { name: 'Breadcrumb' });
  await expect(way).toHaveText('Home / W-1');
  await way.getByRole('link', { name: 'Home' }).click();
  await expect(page).toHaveURL('/');
});

test('an answer repeats its question and leads to the round', async ({ page }) => {
  await answer(page, { pages: [planned] });
  await page.goto('/work-items/W-1');

  const given = page.getByRole('article').filter({ hasText: 'Blue.' });
  await expect(given).toContainText('Which colour?');
  await given.getByRole('link', { name: 'R1' }).click();
  await expect(page.locator(':target')).toContainText('asked R1');
});

test('an address with an entry leads to it, and the way back from a plan to the plan revisions', async ({ page }) => {
  const description = Array.from({ length: 100 }, (_, line) => `Line ${line}.`).join('\n\n');
  await answer(page, { pages: [{ ...planned, description }], plans: { P1: 'The plan.' } });
  await page.goto('/work-items/W-1#R1');
  await expect(page.locator(':target')).toContainText('asked R1');
  await expect(page.locator(':target')).toBeInViewport();

  await page.goto('/work-items/W-1?plan=P1');
  await page.getByRole('main').getByRole('link', { name: 'W-1', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Plan revisions' })).toBeInViewport();
});

test('a plan stays in its place on a phone when it becomes known when it was written', async ({ page }) => {
  // The longest that the line can be in English.
  const written_at = new Date(2026, 11, 20, 12, 50).toISOString();
  const plan_revisions = [{ reference: 'P1', written_at, published: false }];
  await answer(page, { pages: [{ ...planned, plan_revisions }], plans: { P1: 'The plan.' } });
  for (const width of [320, 360, 375, 390]) {
    await page.setViewportSize({ width, height: 844 });
    let letGo = () => {};
    const held = new Promise<void>((resolve) => {
      letGo = resolve;
    });
    await page.route('**/api/work-items/W-1', async (route) => {
      await held;
      await route.fallback();
    });
    await page.goto('/work-items/W-1?plan=P1');
    const text = page.getByText('The plan.');
    await expect(text).toBeVisible();
    const before = await text.boundingBox();
    letGo();
    await expect(page.getByText('not published')).toBeVisible();
    expect(await text.boundingBox(), `at ${width}`).toEqual(before);
  }
});

test('a plan revision that does not exist is not found', async ({ page }) => {
  await answer(page, { pages: [planned] });
  await page.goto('/work-items/W-1?plan=P9');
  await expect(page.getByRole('alert')).toContainText('There is no plan revision P9.');
});

test('a long name of the person has a line of its own on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const name = 'Anna Maria Nowak-Wiśniewska of the documentation team';
  await answer(page, { me: { user: 'ann', name, first_seen_at: at } });
  await page.goto('/');

  await openMenu(page);
  const person = await page.getByText(`Signed in as ${name}`).filter({ visible: true }).boundingBox();
  const links = await navigation(page).boundingBox();
  expect(person?.y).toBeGreaterThanOrEqual((links?.y ?? 0) + (links?.height ?? Number.POSITIVE_INFINITY));
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);
});

test('the menu closes once the navigation stands beside the page', async ({ page }) => {
  await page.setViewportSize(phone);
  await answer(page, {});
  await page.goto('/');
  await openMenu(page);
  await page.setViewportSize({ width: phone.height, height: phone.width });
  await expect(page.getByRole('dialog')).toHaveCount(0);
  // The button that opened it is gone, so the focus goes to what is beside it.
  await expect(page.getByRole('link', { name: 'Omnigrex', exact: true })).toBeFocused();
  await navigation(page).getByRole('link', { name: 'Usage' }).click();
  await expect(page).toHaveURL('/usage');
});

test.describe('on a phone held sideways', () => {
  test.use({ viewport: { width: phone.height, height: phone.width }, isMobile: true, hasTouch: true });

  test('a finger hits every link of the navigation', async ({ page }) => {
    await answer(page, {});
    await page.goto('/');
    await expect(navigation(page)).toBeVisible();
    const links = page.getByRole('banner').getByRole('link');
    await expect(links).toHaveCount(4);
    const heights = await links.evaluateAll((all) => all.map((link) => link.getBoundingClientRect().height));
    expect(Math.min(...heights)).toBeGreaterThanOrEqual(44);
  });
});
