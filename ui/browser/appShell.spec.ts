import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { expectWaiting, menuButton, navigation, openMenu, phone, seen } from './appShell';
import { readsOf, test } from './events';

// Slice D1 of the redesign, the navigation that every page has (RD-3, RD-11; redesign plan sections 3.1 and 3.2).
// Until Home replaces them, Home is the overview, and the inbox has a link of its own.

const at = '2026-12-20T09:00:00Z';
const ann = 'Ann Nowak';

const workItem = (reference: string, title: string, state: Schemas['WorkItemState']): Schemas['WorkItem'] => ({
  reference,
  title,
  repository: 'acme/widgets',
  workflow: 'delivery',
  state,
});
const farewell = workItem('W-3', 'Add a farewell', 'waiting_for_input');
const licence = workItem('W-4', 'Add a licence', 'human_handoff');
const banner = workItem('W-6', 'Add a banner', 'completed');

const waits = (work_item: Schemas['WorkItem']): Schemas['InboxEntry'] => ({ work_item, needed: [] });

const farewellPage: Schemas['WorkItemPage'] = {
  work_item: farewell,
  timeline: [],
  plan_revisions: [{ reference: 'P1', written_at: at, published: true }],
};

const main = (page: Page) => page.getByRole('main');
const linkTo = (page: Page, name: string) => navigation(page).getByRole('link', { name });

/** Checks that the navigation has a link to each page in this order, with the one that starts something new at the top. */
const expectPlaces = (page: Page) =>
  expect(navigation(page).getByRole('link').filter({ hasNotText: 'Omnigrex' })).toHaveText([
    'New Work Item',
    'Home',
    'Inbox',
    'Usage',
  ]);

test('the sidebar leads to each page, marks the one that a person is on, and says who they are', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await answer(page, { pages: [farewellPage] });
  await page.goto('/');
  await expectPlaces(page);
  await expect(menuButton(page)).toHaveCount(0);

  // The person stands at the end, with the first letter of the name.
  const person = seen(page, ann);
  await expect(person).toBeVisible();
  await expect(seen(page, 'A')).toBeVisible();
  const [last, name] = [await linkTo(page, 'Usage').boundingBox(), await person.boundingBox()];
  expect(name?.y).toBeGreaterThan(last?.y ?? Number.POSITIVE_INFINITY);

  const marked = navigation(page).locator('[aria-current="page"]');
  for (const { name, path } of [
    { name: 'Inbox', path: '/inbox' },
    { name: 'Usage', path: '/usage' },
    { name: 'New Work Item', path: '/work-items/new' },
    { name: 'Home', path: '/' },
  ]) {
    await linkTo(page, name).click();
    await expect(page).toHaveURL(path);
    await expect(linkTo(page, name)).toHaveAttribute('aria-current', 'page');
    await expect(marked).toHaveCount(1);
  }
  await page.goto('/?state=closed');
  await expect(linkTo(page, 'Home')).toHaveAttribute('aria-current', 'page');
  // A Work Item is none of these pages.
  await page.goto('/work-items/W-3');
  await expect(linkTo(page, 'Home')).toBeVisible();
  await expect(marked).toHaveCount(0);
});

test.describe('navigation-works-on-a-phone', () => {
  test.use({ viewport: phone, isMobile: true, hasTouch: true });

  const expectFits = async (page: Page) =>
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(phone.width);

  /** Checks that a finger can hit every link and button that is shown, except those of the page itself. */
  const expectTouchable = async (page: Page) => {
    const low = await page.locator(':is(a, button):not(main *)').evaluateAll((controls) =>
      controls
        .filter((control) => control.checkVisibility())
        .map((control) => ({
          name: control.getAttribute('aria-label') ?? control.textContent,
          height: Math.round(control.getBoundingClientRect().height),
        }))
        .filter(({ height }) => height < 44),
    );
    expect(low, 'the controls lower than 44 pixels').toEqual([]);
  };

  test('by touch', async ({ page }) => {
    await answer(page, { inbox: [waits(farewell), waits(licence)] });
    await page.goto('/');
    await expect(main(page)).toContainText('No active Work Items');
    await expect(menuButton(page)).toBeVisible();
    await expect(navigation(page)).toHaveCount(0);
    await expectFits(page);
    await expectTouchable(page);

    await menuButton(page).tap();
    for (const name of ['Home', 'Inbox', 'Usage', 'New Work Item']) {
      await expect(linkTo(page, name)).toBeInViewport({ ratio: 1 });
    }
    await expect(linkTo(page, 'Home')).toHaveAttribute('aria-current', 'page');
    await expect(seen(page, ann)).toBeInViewport({ ratio: 1 });
    await expectWaiting(page, 2);
    await expectFits(page);
    await expectTouchable(page);

    await linkTo(page, 'Usage').tap();
    await expect(page).toHaveURL('/usage');
    await expect(main(page)).toContainText(/no usage/i);
    await expect(navigation(page)).toHaveCount(0);
    await openMenu(page);
    await expect(linkTo(page, 'Usage')).toHaveAttribute('aria-current', 'page');
  });

  test('with New Work Item in the bar beside the menu, and at the top of the menu', async ({ page }) => {
    await answer(page, {});
    await page.goto('/');
    await expect(menuButton(page)).toBeVisible();
    // The overview has a link of the same name.
    const start = page.getByRole('link', { name: 'New Work Item', exact: true }).and(page.locator(':not(main *)'));
    await expect(start).toBeInViewport({ ratio: 1 });
    await expect(navigation(page)).toHaveCount(0);
    expect(Math.round((await start.boundingBox())?.height ?? 0)).toBeGreaterThanOrEqual(44);
    await expectFits(page);

    await start.tap();
    await expect(page).toHaveURL('/work-items/new');
    await expect(page.getByRole('heading', { name: 'New Work Item', level: 1 })).toBeVisible();
    await expect(start).toBeInViewport({ ratio: 1 });
    await expect(navigation(page)).toHaveCount(0);
    await openMenu(page);
    await expectPlaces(page);
  });

  test('by keyboard', async ({ page }) => {
    await answer(page, {});
    await page.goto('/');
    const menu = menuButton(page).first();
    await expect(menu).toBeVisible();

    /** Goes on with Tab until control has the focus. */
    const tabTo = async (control: Locator) => {
      await expect(control).toBeVisible();
      const focused = () => control.evaluate((element) => element === document.activeElement);
      for (let presses = 0; presses < 12 && !(await focused()); presses++) {
        await page.keyboard.press('Tab');
      }
      await expect(control).toBeFocused();
    };
    await tabTo(menu);
    await page.keyboard.press('Enter');
    await expect(navigation(page)).toBeVisible();
    await tabTo(linkTo(page, 'Usage'));
    await page.keyboard.press('Escape');
    await expect(navigation(page)).toHaveCount(0);
    await expect(menu).toBeFocused();

    // The button that closes it is in the menu, or is the one that opened it.
    await page.keyboard.press('Space');
    await expect(navigation(page)).toBeVisible();
    await tabTo(page.getByRole('button', { name: /close|menu|navigation/i }).last());
    await page.keyboard.press('Enter');
    await expect(navigation(page)).toHaveCount(0);
    await expect(menu).toBeFocused();

    await page.keyboard.press('Enter');
    await tabTo(linkTo(page, 'Inbox'));
    await page.keyboard.press('Enter');
    await expect(page).toHaveURL('/inbox');
  });

  test('with a long name of the person', async ({ page }) => {
    const name = 'Anna Maria Nowak-Wiśniewska of the documentation team';
    await answer(page, { me: { user: 'ann', name, first_seen_at: at } });
    await page.goto('/');
    await expectFits(page);
    await openMenu(page);
    await expect(seen(page, name)).toBeInViewport({ ratio: 1 });
    await expectFits(page);
  });
});

test('count-shows-all-that-waits on every page, whatever that page shows', async ({ page }) => {
  await answer(page, {
    inbox: [waits(farewell), waits(licence), waits(banner)],
    involved: ['W-4'],
    pages: [farewellPage],
    plans: { P1: 'The plan.' },
  });
  for (const { path, shown } of [
    { path: '/', shown: 'No active Work Items' },
    { path: '/?state=closed&repository=acme%2Fgadgets', shown: 'No Work Item matches these filters' },
    { path: '/inbox', shown: '3 Work Items wait' },
    { path: '/inbox?involving_me=true', shown: '1 Work Item waits' },
    { path: '/usage', shown: /no usage/i },
    { path: '/work-items/new', shown: 'There is no repository to work in' },
    { path: '/work-items/W-3', shown: 'Add a farewell' },
    { path: '/work-items/W-3?plan=P1', shown: 'The plan.' },
    { path: '/work-items/W-9', shown: 'There is no Work Item W-9.' },
  ]) {
    await page.goto(path);
    await expect(main(page)).toContainText(shown);
    await expectWaiting(page, 3);
  }
});

test('count-shows-all-that-waits as it changes, and no number once nothing waits', async ({ page, events }) => {
  // The page of one Work Item reads nothing else when another one changes, but the count does.
  await answer(page, { inbox: [waits(farewell), waits(licence), waits(banner)], pages: [farewellPage] });
  await page.goto('/work-items/W-3');
  await expectWaiting(page, 3);
  await expect.poll(events.open).toBe(1);
  await page.evaluate(() => document.documentElement.setAttribute('data-marked', ''));

  await answer(page, { inbox: [waits(farewell)], pages: [farewellPage] });
  events.changed('W-4', 'W-6');
  await expectWaiting(page, 1);
  await answer(page, { pages: [farewellPage] });
  events.changed('W-3');
  await expectWaiting(page, 0);
  await expect(page.locator('html[data-marked]'), 'the page was not loaded again').toHaveCount(1);

  const reads = readsOf(page);
  await page.goto('/');
  await expect.poll(() => reads.of('/api/inbox')).toBeGreaterThan(0);
  await expect(main(page)).toContainText('No active Work Items');
  await expectWaiting(page, 0);
});

test('a count that cannot be read is no number, and leaves the page as it is', async ({ page, events }) => {
  const fails = () =>
    page.route('**/api/inbox*', (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));
  const reads = readsOf(page);
  await answer(page, { workItems: [farewell], pages: [farewellPage] });
  await fails();
  await page.goto('/');
  await expect(linkTo(page, 'Home')).toBeVisible();
  await expect.poll(() => reads.of('/api/inbox')).toBeGreaterThan(0);
  await expect(page.getByRole('row', { name: 'W-3' })).toBeVisible();
  await expectWaiting(page, 0);
  await expect(page.getByRole('alert')).toHaveCount(0);

  await linkTo(page, 'Usage').click();
  await expect(main(page)).toContainText(/no usage/i);
  await expectWaiting(page, 0);

  // It catches up by itself, also after a failure in between, although nothing changes any more.
  await answer(page, { inbox: [waits(farewell), waits(licence)] });
  await expectWaiting(page, 2, { timeout: 15_000 });
  await expect.poll(events.open).toBe(1);
  await fails();
  const before = reads.of('/api/inbox');
  events.changed('W-4');
  await expect.poll(() => reads.of('/api/inbox')).toBeGreaterThan(before);
  await expect(page.getByRole('alert')).toHaveCount(0);
  await answer(page, { inbox: [waits(farewell), waits(licence), waits(banner)] });
  await expectWaiting(page, 3, { timeout: 15_000 });
});
