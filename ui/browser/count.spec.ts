import type { Page, Route } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { expectWaiting, navigation } from './appShell';
import { readsOf, test } from './events';

// What the count in the navigation and the rest of the page do to each other when reads fail (slice D1 of the redesign).
// appShell.spec.ts covers what the count shows.

const at = '2026-12-20T09:00:00Z';
const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'running',
  active_stage: 'develop',
};
const licence: Schemas['WorkItem'] = { ...farewell, reference: 'W-4', title: 'Add a licence', state: 'idle' };
const waits = (work_item: Schemas['WorkItem']): Schemas['InboxEntry'] => ({ work_item, needed: [] });
const everything: Parameters<typeof answer>[1] = {
  workItems: [farewell],
  inbox: [waits(farewell), waits(licence)],
  involved: ['W-3'],
  pages: [
    {
      work_item: farewell,
      timeline: [],
      plan_revisions: [{ reference: 'P1', written_at: at, published: true }],
    },
  ],
  plans: { P1: 'The plan.' },
};

/** Has the read of all that wait fail from now on, and leaves the one of what involves the person alone. */
const allFail = (page: Page) =>
  page.route('**/api/inbox', (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));

/** The clock of a page goes on in many short steps, between which the answers can come. */
const steps = { intervals: [50], timeout: 20_000 };

const behind = (page: Page) => page.getByText('This page does not update by itself now.');

/** Checks how many Work Items Home lists under "Needs you". */
const expectNeeding = (page: Page, count: number) =>
  expect(page.getByRole('region', { name: 'Needs you' }).getByRole('listitem')).toHaveCount(count);

for (const { path, shown } of [
  { path: '/usage', shown: 'No usage yet' },
  { path: '/work-items/W-3', shown: 'bash running' },
  { path: '/?involving_me=true', shown: 'Add a farewell' },
]) {
  test(`a count that fails again and again leaves the event stream of ${path} alone`, async ({ page, events }) => {
    await page.clock.install();
    events.runs({ work_item: 'W-3', stage: 'develop', tool: { name: 'bash', status: 'running' } });
    await answer(page, everything);
    await allFail(page);
    const reads = readsOf(page);
    await page.goto(path);
    await expect(page.getByRole('main')).toContainText(shown);
    await expect.poll(events.open).toBe(1);

    // It tries again by itself, with the stream open all the time.
    const failed = reads.of('/api/inbox');
    await expect
      .poll(
        async () => {
          await page.clock.runFor(1000);
          return reads.of('/api/inbox') - failed;
        },
        { intervals: [100] },
      )
      .toBeGreaterThan(2);
    await expect(page.getByRole('main')).toContainText(shown);
    await expect(behind(page)).toHaveCount(0);
    expect(events.asked()).toBe(1);
  });
}

/** Holds back the next read of all that wait. The returned function has it fail. */
async function holdAll(page: Page): Promise<() => Promise<void>> {
  const held = Promise.withResolvers<Route>();
  let first = true;
  await page.route('**/api/inbox', (route) => {
    if (!first) {
      return route.fallback();
    }
    first = false;
    held.resolve(route);
  });
  return async () => (await held.promise).fulfill({ status: 500, json: { error: 'It failed.' } });
}

test('a read of the whole inbox that fails after the filter was switched on leaves the event stream alone', async ({
  page,
  events,
}) => {
  await page.clock.install();
  await answer(page, everything);
  const fail = await holdAll(page);
  await page.goto('/');
  await expect.poll(events.open).toBe(1);
  await page.getByRole('checkbox', { name: /involving me/i }).check();
  await expectNeeding(page, 1);

  await fail();
  // The number comes with the next read, which follows the failure.
  await expect
    .poll(
      async () => {
        await page.clock.runFor(1000);
        return navigation(page).getByText('2 waiting').count();
      },
      { intervals: [100] },
    )
    .toBe(1);
  await expectNeeding(page, 1);
  await expect(behind(page)).toHaveCount(0);
  expect(events.asked()).toBe(1);
});

test('an update of the whole inbox that fails after the filter was switched on is tried again', async ({
  page,
  events,
}) => {
  await page.clock.install();
  await answer(page, everything);
  await page.goto('/');
  const mine = page.getByRole('checkbox', { name: /only involving me/i });
  await expect(mine).toBeVisible();
  await expect(page.getByRole('main')).toContainText('Add a licence');
  await expectWaiting(page, 2);
  await expect.poll(events.open).toBe(1);

  // One more waits. The read of it is under way while the person switches the filter on.
  const more = [waits(farewell), waits(licence), waits({ ...licence, reference: 'W-5', title: 'Add a logo' })];
  await answer(page, { ...everything, inbox: more });
  const fail = await holdAll(page);
  const underWay = page.waitForRequest('**/api/inbox');
  events.changed('W-5');
  await underWay;
  await mine.check();
  await expect(page.getByRole('main')).not.toContainText('Add a licence');

  await fail();
  await expect
    .poll(
      async () => {
        await page.clock.runFor(1000);
        return navigation(page).getByText(/\b3\b/).count();
      },
      { intervals: [100] },
    )
    .toBe(1);
  await expectWaiting(page, 3);
  await expect(page.getByRole('main')).not.toContainText('Add a l');
  await expect(behind(page)).toHaveCount(0);
  expect(events.asked()).toBe(1);
});

test('a count under way that fails after the filter was switched off says nothing on Home', async ({
  page,
  events,
}) => {
  await page.clock.install();
  await answer(page, everything);
  const fail = await holdAll(page);
  await page.goto('/?involving_me=true');
  await expectNeeding(page, 1);
  await expect.poll(events.open).toBe(1);
  await page.getByRole('checkbox', { name: /involving me/i }).uncheck();
  // The page reads anew in place of what is under way.
  await expectNeeding(page, 2);

  await fail();
  await page.clock.runFor(10_000);
  await expectNeeding(page, 2);
  await expect(page.getByRole('alert')).toHaveCount(0);
  expect(events.asked()).toBe(1);
});

test('a Home that cannot read the inbox begins the stream again, and says that it does not update', async ({
  page,
  events,
}) => {
  await page.clock.install();
  await answer(page, everything);
  await page.goto('/');
  await expectNeeding(page, 2);
  await expect.poll(events.open).toBe(1);

  await allFail(page);
  events.changed('W-4');
  await expect
    .poll(async () => {
      await page.clock.runFor(1000);
      return events.asked();
    })
    .toBeGreaterThan(2);
  await page.clock.runFor(30_000);
  await expect(behind(page)).toBeVisible();
  // What there was stays.
  await expectNeeding(page, 2);

  await answer(page, { ...everything, inbox: [waits(licence)] });
  await expect
    .poll(async () => {
      await page.clock.runFor(5000);
      return behind(page).count();
    })
    .toBe(0);
  await expectNeeding(page, 1);
});

test('one list of Home that cannot be read anew is enough to say that it does not update', async ({ page, events }) => {
  await page.clock.install();
  await answer(page, { ...everything, inbox: [waits(licence)] });
  await page.goto('/');
  await expect(page.getByRole('row', { name: 'W-3' })).toBeVisible();
  await expect.poll(events.open).toBe(1);

  await page.route('**/api/work-items', async (route) => {
    // The inbox is read well before, while the stream is open.
    await new Promise((resolve) => setTimeout(resolve, 50));
    await route.fulfill({ status: 500, json: { error: 'It failed.' } });
  });
  events.changed('W-3');
  await expect
    .poll(async () => {
      await page.clock.runFor(1000);
      return behind(page).count();
    }, steps)
    .toBe(1);
  // The stream opens again, and the inbox is read well each time, but the page is still behind.
  const asked = events.asked();
  await expect
    .poll(async () => {
      await page.clock.runFor(2000);
      expect(await behind(page).count()).toBe(1);
      return events.asked();
    }, steps)
    .toBeGreaterThan(asked + 2);
  await expect(page.getByRole('row', { name: 'W-3' })).toBeVisible();

  await answer(page, { ...everything, inbox: [waits(licence)] });
  await expect
    .poll(async () => {
      await page.clock.runFor(2000);
      return behind(page).count();
    }, steps)
    .toBe(0);
});

for (const { place, path, shown } of [
  { place: 'the form for a new Work Item', path: '/work-items/new', shown: 'There is no repository to work in' },
  { place: 'a plan revision', path: '/work-items/W-3?plan=P1', shown: 'The plan.' },
]) {
  test(`${place} does not say that it does not update, since it never does`, async ({ page, events }) => {
    await page.clock.install();
    events.answers('with an error');
    await answer(page, everything);
    await page.goto(path);
    await expect(page.getByRole('main')).toContainText(shown);
    await page.clock.runFor(40_000);
    await expectWaiting(page, 2);
    await expect(behind(page)).toHaveCount(0);
  });
}

test('the inbox is read again when a person wants to see all of it', async ({ page }) => {
  await answer(page, everything);
  const reads = readsOf(page);
  await page.goto('/?involving_me=true');
  await expectNeeding(page, 1);
  await reads.forget();

  // Nobody tells that anything changed.
  await answer(page, {
    ...everything,
    inbox: [waits(farewell), waits(licence), waits({ ...licence, reference: 'W-5' })],
  });
  await page.getByRole('checkbox', { name: /involving me/i }).uncheck();
  await expectNeeding(page, 3);
  expect(reads.of('/api/inbox')).toBe(1);
});
