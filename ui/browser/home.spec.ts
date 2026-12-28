import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { expectWaiting, navigation, openMenu, phone } from './appShell';
import { contrasts } from './contrast';
import { test } from './events';

// Slice D3 of the redesign, Home (RD-3, RD-6, RD-7, RD-9, RD-10, RD-12, RD-15; redesign plan section 3.2; decision 0119).
// How it looks is reviewed on screenshots.

const desktop = { width: 1440, height: 900 };
const sizes = [desktop, phone];

const now = Date.parse('2026-12-28T12:00:00Z');
const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
const site = 'https://code.example/acme/widgets';
const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };

const workItem = (
  item: Pick<Schemas['WorkItem'], 'reference' | 'title' | 'state'> & Partial<Schemas['WorkItem']>,
): Schemas['WorkItem'] => ({ repository: 'acme/widgets', workflow: 'delivery', ...item });
const proposal = (number: number) => ({ name: `Pull Request #${number}`, url: `${site}/pull/${number}` });
const asks = (minutes: number, text: string): Schemas['TimelineEntry'] => ({
  kind: 'question_round',
  at: ago(minutes),
  author: developer,
  reference: 'R1',
  open: true,
  questions: [{ id: 'q', text }],
});
const reported = (minutes: number, text: string): Schemas['TimelineEntry'] => ({
  kind: 'outcome',
  at: ago(minutes),
  author: developer,
  stage: 'develop',
  outcome: 'done',
  text,
});

const banner = workItem({
  reference: 'W-8',
  title: 'Add a banner',
  state: 'completed',
  change_proposal: proposal(377),
});
const farewell = workItem({
  reference: 'W-3',
  title: 'Add a farewell',
  state: 'waiting_for_input',
  repository: 'acme/gadgets',
  active_stage: 'develop',
});
const names = workItem({
  reference: 'W-5',
  title: 'Look at the names',
  state: 'idle',
  repository: 'acme/gadgets',
  workflow: 'audit',
});
const licence = workItem({
  reference: 'W-4',
  title: 'Choose a licence',
  state: 'human_handoff',
  repository: 'acme/tools',
});
// The question of its agent needs no answer any more.
const logo = workItem({
  reference: 'W-6',
  title: 'Draw a logo',
  state: 'waiting_for_input',
  merged: true,
  change_proposal: proposal(380),
});

type Needed = {
  entry: Schemas['InboxEntry'];
  /** What tells its state, and what a person has to do. */
  says: (string | RegExp)[];
  /** How long it waits. */
  waits: string;
  button: string;
  leads: string | RegExp;
};

/** One entry of each kind, in the order of the API: the one that waits longest comes first, whatever its kind and number. */
const needed: Needed[] = [
  {
    entry: { work_item: banner, needed: [reported(26 * 60, 'The review approved the banner.')] },
    says: [/completed|merge/i, 'The review approved the banner.', /merge/i],
    waits: '1 d 2 h',
    button: 'Open Pull Request #377',
    leads: `${site}/pull/377`,
  },
  {
    entry: { work_item: farewell, needed: [asks(130, 'Which file should it be in?')] },
    says: [/question|input/i, 'Which file should it be in?'],
    waits: '2 h 10 min',
    button: 'Answer',
    // Until D5 the form is in the timeline.
    leads: '/work-items/W-3#R1',
  },
  {
    entry: { work_item: names, needed: [reported(48, 'Two names are too long.')] },
    says: [/idle|choice|choose how/i, 'Two names are too long.'],
    waits: '48 min',
    button: 'Choose',
    leads: '/work-items/W-5#actions',
  },
  {
    entry: {
      work_item: licence,
      needed: [
        {
          kind: 'human_handoff',
          at: ago(35),
          author: { kind: 'omnigrex', name: 'Omnigrex' },
          attempt: 1,
          cause: 'The agent needs a human decision.',
          text: 'Two licences would do.',
        },
      ],
    },
    says: ['Human Handoff', 'The agent needs a human decision.', 'Two licences would do.'],
    waits: '35 min',
    button: 'Resume',
    leads: '/work-items/W-4#actions',
  },
  {
    entry: { work_item: logo, needed: [{ ...asks(5, 'Which colour?'), open: undefined }] },
    says: [/merged|no answer/i, /close/i],
    waits: '5 min',
    button: 'Open',
    leads: /^\/work-items\/W-6(#actions)?$/,
  },
];

const greeting = workItem({
  reference: 'W-21',
  title: 'Say hello',
  state: 'running',
  active_stage: 'ci',
  stage_waits: { for: 'checks', since: ago(4) },
  change_proposal: proposal(382),
  started_at: ago(27),
});
const review = workItem({
  reference: 'W-22',
  title: 'Keep the filters',
  state: 'running',
  repository: 'acme/gadgets',
  active_stage: 'review',
  started_at: ago(65),
});
const backup = workItem({
  reference: 'W-23',
  title: 'Describe a backup',
  state: 'running',
  repository: 'acme/gadgets',
  workflow: 'audit',
  active_stage: 'develop',
  stage_waits: { for: 'free_agent', since: ago(3) },
  started_at: ago(50),
});

const closed = [
  workItem({ reference: 'W-9', title: 'Sort the lists', state: 'closed', started_at: ago(9000) }),
  workItem({ reference: 'W-10', title: 'Name the pages', state: 'closed', started_at: ago(8000) }),
  workItem({
    reference: 'W-2',
    title: 'Check the links',
    state: 'closed',
    repository: 'acme/gadgets',
    started_at: ago(10_000),
  }),
];
const others = [
  ...closed,
  workItem({ reference: 'W-12', title: 'Shorten the guide', state: 'completed', started_at: ago(7000) }),
  { reference: 'W-13', title: 'Explain the menu', repository: 'acme/widgets', state: 'not_started' as const },
];

const pageOf = (work_item: Schemas['WorkItem'], ...timeline: Schemas['TimelineEntry'][]): Schemas['WorkItemPage'] => ({
  work_item,
  timeline,
  plan_revisions: [],
});

const inbox = needed.map(({ entry }) => entry);
const everything: Parameters<typeof answer>[1] = {
  // As the API does, the active ones include those that wait for a person.
  workItems: [names, greeting, farewell, review, logo, backup, banner, licence, ...others],
  inbox,
  involved: ['W-3', 'W-4'],
  pages: inbox.map((entry) => pageOf(entry.work_item, ...entry.needed)),
  actions: {
    'W-4': { actions: [{ kind: 'resume', input: 'optional', admissible: true, key: 'resume' }] },
    'W-5': { actions: [{ kind: 'declared', name: 'implement', input: 'optional', admissible: true, key: 'go' }] },
  },
};

const parts = ['Needs you', 'Running', 'Other Work Items'] as const;

/** The part of Home that has the heading name, which is all around that heading and no other of these headings. */
function part(page: Page, name: (typeof parts)[number]): Locator {
  const heading = (of: string) => page.getByRole('heading', { name: new RegExp(`^${of}`) });
  return parts
    .filter((other) => other !== name)
    .reduce(
      (found, other) => found.filter({ hasNot: heading(other) }),
      page.locator('main *').filter({ has: heading(name) }),
    )
    .first();
}

/** Finds a reference, also where the next cell of a table follows it at once. */
const numbered = (reference: string) => new RegExp(`${reference}(?!\\d)`);

/** The Work Items that a part lists, each as a row of a table or an item of a list. */
const listed = (within: Locator) =>
  within.getByRole('row').or(within.getByRole('listitem')).filter({ hasText: /W-\d/ });
const one = (within: Locator, { reference }: { reference: string }) =>
  listed(within).filter({ hasText: numbered(reference) });

/** Checks which Work Items a part lists, in this order. */
const expectListed = (within: Locator, items: { reference: string }[], options?: { timeout: number }) =>
  expect(listed(within)).toHaveText(
    items.map(({ reference }) => numbered(reference)),
    options,
  );

/** Checks which Work Items a part lists, for which the plan gives no order. */
const expectAll = async (within: Locator, items: { reference: string }[], options?: { timeout: number }) => {
  await expect(within).toBeVisible();
  await expect(listed(within)).toHaveCount(items.length, options);
  for (const item of items) {
    await expect(one(within, item)).toBeVisible(options);
  }
};

/** What a person can press in an entry of "Needs you", besides its title. */
const buttonOf = (entry: Locator, title: string) =>
  entry.getByRole('link').or(entry.getByRole('button')).filter({ hasNotText: title });

const onlyMine = (page: Page) => part(page, 'Needs you').getByRole('checkbox', { name: /only involving me/i });
const filter = (page: Page, name: 'Repository' | 'Workflow') => page.getByRole('combobox', { name });
const filterButton = (page: Page) => page.getByRole('main').getByRole('button', { name: /filter/i });
const other = (page: Page, name: RegExp) => part(page, 'Other Work Items').getByRole('combobox', { name });

/** Opens the other Work Items as a person does, by their name. */
async function openOthers(page: Page): Promise<void> {
  await expect(part(page, 'Other Work Items')).toBeVisible();
  await part(page, 'Other Work Items')
    .getByText(/^\s*Other Work Items/)
    .first()
    .click();
  await expect(other(page, /state/i)).toBeVisible();
}

/** Chooses the option whose text has the words. */
async function choose(select: Locator, words: RegExp): Promise<void> {
  const option = select.getByRole('option').filter({ hasText: words });
  await expect(option).toHaveCount(1);
  await select.selectOption({ label: (await option.innerText()).trim() });
}

const expectFits = async (page: Page) =>
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);

const nothing = /nothing|nobody|\bnone\b|\bno (active |other |running )?work items?/i;

for (const viewport of sizes) {
  test.describe(`${viewport.width} wide`, () => {
    test.use({ viewport });

    test('needs-you-longest-wait-first', async ({ page }) => {
      await page.clock.install({ time: now });
      await answer(page, everything);
      await page.goto('/');
      await expect(page.getByRole('heading', { name: 'Home', level: 1 })).toBeVisible();
      await expect(page).toHaveTitle(/^Home\b.*Omnigrex/);
      const needs = part(page, 'Needs you');
      await expect(needs).toBeVisible();
      await expectListed(
        needs,
        inbox.map(({ work_item }) => work_item),
      );

      for (const { entry, says, waits, button, leads } of needed) {
        const { title, reference } = entry.work_item;
        const shown = one(needs, entry.work_item);
        for (const text of [reference, ...says, waits]) {
          await expect(shown, `${reference} under "Needs you"`).toContainText(text);
        }
        await expect(shown.getByRole('link', { name: title })).toHaveAttribute(
          'href',
          new RegExp(`^/work-items/${reference}(#|$)`),
        );
        await expect(buttonOf(shown, title), `the buttons of ${reference}`).toHaveCount(1);
        await expect(buttonOf(shown, title)).toContainText(button);
        await expect(buttonOf(shown, title)).toHaveAttribute('href', leads);
        // An icon tells the state, too, and the only other one is that of a link that leaves Omnigrex.
        const icons = await shown.locator('svg').count();
        expect(icons, `the icons of ${reference}`).toBeGreaterThan(await buttonOf(shown, title).locator('svg').count());
      }
      await expect(one(needs, logo), 'nobody has to answer after the merge').not.toContainText('Which colour?');
      const leaving = buttonOf(one(needs, banner), banner.title);
      await expect(leaving).toHaveAccessibleDescription(/leaves Omnigrex/i);
      await expect(leaving.locator('svg')).toHaveCount(1);
      await expectFits(page);

      await page.clock.runFor(120_000);
      await expect(one(needs, farewell), 'the time goes on').toContainText('2 h 12 min');
    });

    test('needs-you-longest-wait-first with at most two lines of what is asked', async ({ page }) => {
      const long = Array.from({ length: 8 }, (_, index) => `Question ${index} is about the file and its name.`);
      const items = ['W-31', 'W-32', 'W-33'].map((reference) => ({ ...farewell, reference }));
      await answer(page, {
        inbox: ['Which file?', long.join(' '), long.join('\n\n')].map((text, index) => ({
          work_item: items[index] ?? farewell,
          needed: [asks(5, text)],
        })),
      });
      await page.goto('/');
      const needs = part(page, 'Needs you');
      await expect(needs).toBeVisible();
      await expectListed(needs, items);
      const heights: number[] = [];
      for (const item of items) {
        await expect(one(needs, item)).toContainText(/Which file\?|Question 0 is about the file/);
        heights.push((await one(needs, item).boundingBox())?.height ?? Number.POSITIVE_INFINITY);
      }
      const [short = 0, ...longer] = heights;
      for (const height of longer) {
        // One line more than the entry that needs a single one.
        expect(height - short, 'the height that the long question adds').toBeLessThanOrEqual(30);
      }
      await expectFits(page);
    });

    test('running tells what the agent does or what the Stage waits for, and for how long', async ({
      page,
      events,
    }) => {
      await page.clock.install({ time: now });
      const unknown = { ...review, reference: 'W-24', title: 'Read the docs' };
      const undated = { ...greeting, reference: 'W-25', title: 'Fix a typo', stage_waits: { for: 'checks' as const } };
      events.runs({
        work_item: 'W-22',
        stage: 'review',
        tool: { name: 'bash', status: 'running' },
        steps_used: 14,
        step_limit: 60,
      });
      const items = [greeting, review, backup, unknown, undated];
      await answer(page, { workItems: items });
      await page.goto('/');
      await expectAll(part(page, 'Running'), items);
      const running = part(page, 'Running');
      // Only a wide screen has room for a table.
      await expect(running.getByRole('table')).toHaveCount(viewport === phone ? 0 : 1);
      await expect(running.getByRole('listitem').filter({ hasText: 'W-21' })).toHaveCount(viewport === phone ? 1 : 0);

      for (const { item, says } of [
        { item: greeting, says: ['ci', /waiting for CI/i, '4 min', '27 min'] },
        { item: review, says: ['review', 'bash', '14 of 60', '1 h 5 min'] },
        { item: backup, says: ['develop', /waiting for a free agent/i, '3 min', '50 min'] },
        { item: unknown, says: ['review', '1 h 5 min'] },
        { item: undated, says: ['ci', /waiting for CI/i, '27 min'] },
      ]) {
        const shown = one(running, item);
        for (const text of [item.title, ...says]) {
          await expect(shown, `${item.reference} under "Running"`).toContainText(text);
        }
        await expect(shown.getByRole('link', { name: item.title })).toHaveAttribute(
          'href',
          `/work-items/${item.reference}`,
        );
        await expect(shown).not.toContainText(/NaN|Invalid|undefined|null/);
        if (viewport !== phone) {
          await expect(shown).toContainText(item.repository);
        }
      }
      if (viewport !== phone) {
        const leaving = one(running, greeting).getByRole('link', { name: 'Pull Request #382' });
        await expect(leaving).toHaveAttribute('href', `${site}/pull/382`);
        await expect(leaving).toHaveAccessibleDescription(/leaves Omnigrex/i);
      }
      await expect(one(running, unknown)).not.toContainText(/waiting for|\d steps?/i);
      await expect(one(running, review)).not.toContainText(/waiting for/i);
      await expectFits(page);

      await page.clock.runFor(120_000);
      await expect(one(running, greeting), 'the time goes on').toContainText('6 min');

      // An agent takes the work, which the stream tells.
      await expect.poll(events.open).toBe(1);
      await answer(page, { workItems: [greeting, review, { ...backup, stage_waits: undefined }, unknown, undated] });
      events.runs({ work_item: 'W-23', stage: 'develop', tool: { name: 'read', status: 'running' } });
      events.changed('W-23');
      await expect(one(running, backup)).toContainText('read');
      await expect(one(running, backup)).not.toContainText(/waiting for/i, { timeout: 10_000 });
    });

    test('each part says so when it is empty', async ({ page }) => {
      await answer(page, {});
      await page.goto('/');
      await expect(part(page, 'Needs you')).toContainText(nothing);
      await expect(part(page, 'Running')).toContainText(nothing);
      await openOthers(page);
      await choose(other(page, /state/i), /^dormant/i);
      await expect(part(page, 'Other Work Items')).toContainText(nothing);
      await expect(page.getByRole('alert')).toHaveCount(0);
      await expectFits(page);
    });

    test('long names do not make Home scroll sideways', async ({ page, events }) => {
      const long = {
        repository: 'some-organisation/documentation_and_websites_of_every_product',
        workflow: 'delivery-with-planning-and-thorough-review',
        title: 'Move internal/coordinator/repository/repositorytest/collaboration_integrity_r4_with_a_long_name.go',
        change_proposal: proposal(123456),
      };
      const text = `See \`${long.title.slice(5)}\` and https://code.example/${long.title.slice(5)}.`;
      events.runs({
        work_item: 'W-22',
        stage: 'thorough_review_of_everything',
        tool: { name: 'omnigrex_list_change_proposal_comments', status: 'running' },
        steps_used: 1234,
        step_limit: 2000,
      });
      await answer(page, {
        workItems: [
          { ...review, ...long, active_stage: 'thorough_review_of_everything' },
          { ...backup, ...long },
          { ...closed[0], ...long, reference: 'W-9', state: 'closed' },
        ],
        inbox: [
          { work_item: { ...farewell, ...long }, needed: [asks(5, text)] },
          { work_item: { ...banner, ...long }, needed: [reported(5, text)] },
        ],
      });
      await page.goto('/');
      await expectListed(part(page, 'Needs you'), [farewell, banner]);
      await expectAll(part(page, 'Running'), [review, backup]);
      await expect(part(page, 'Running')).toContainText('omnigrex_list_change_proposal_comments');
      await openOthers(page);
      await choose(other(page, /state/i), /^closed/i);
      await expectListed(part(page, 'Other Work Items'), [{ reference: 'W-9' }]);
      await expectFits(page);
    });

    for (const colorScheme of ['light', 'dark'] as const) {
      test(`Home can be read, and no button of it stands out, ${colorScheme}`, async ({ page, events }) => {
        await page.clock.install({ time: now });
        await page.emulateMedia({ colorScheme });
        events.runs({ work_item: 'W-22', stage: 'review', steps_used: 14, step_limit: 60 });
        await answer(page, everything);
        await page.goto('/');
        await expectListed(
          part(page, 'Needs you'),
          inbox.map(({ work_item }) => work_item),
        );
        await expectAll(part(page, 'Running'), [greeting, review, backup]);
        await expect(part(page, 'Running')).toContainText('14 of 60');
        await openOthers(page);
        await choose(other(page, /state/i), /^closed/i);
        await expectAll(part(page, 'Other Work Items'), closed);

        const { texts, light } = await contrasts(page, 'main, main *');
        const measured = texts.map(({ text }) => text).join(' ');
        for (const text of ['Needs you', 'Answer', '48 min', 'Human Handoff', '14 of 60', 'Sort the lists']) {
          expect(measured).toContain(text);
        }
        expect(measured).toMatch(/waiting for a free agent/i);
        expect(
          texts.filter(({ contrast }) => contrast < 4.5),
          'the texts with too little contrast',
        ).toEqual([]);
        expect(light, 'whether the text is darker than the page').toBe(colorScheme === 'light');

        // Each of the buttons only leads somewhere, so none is filled (section 3.1).
        const packed = (words: string) => words.replaceAll(' ', '');
        const behind = (words: string) =>
          texts.find(({ text }) => packed(text) === packed(words))?.behind ?? Number.NaN;
        for (const { button } of needed) {
          const [one = 0, two = 0] = [behind(button), behind('Needs you')].sort((a, b) => b - a);
          expect((one + 0.05) / (two + 0.05), `how much ${button} stands out`).toBeLessThan(1.5);
        }

        // The icon of what waits for a free agent is grey (RD-12).
        const colour = await one(part(page, 'Running'), backup)
          .locator('svg')
          .first()
          .evaluate((icon) => {
            const context = document.createElement('canvas').getContext('2d');
            if (!context) {
              throw new Error('there is no canvas to paint the colour on');
            }
            context.fillStyle = getComputedStyle(icon).color;
            context.fillRect(0, 0, 1, 1);
            return [...context.getImageData(0, 0, 1, 1).data].slice(0, 3);
          });
        expect(Math.max(...colour) - Math.min(...colour), `how far ${colour} is from grey`).toBeLessThan(60);
      });
    }
  });
}

/** Has the page say when it shows a link with one of titles twice, however shortly. */
const watchForTwins = (page: Page, titles: string[]) =>
  page.addInitScript((titles) => {
    new MutationObserver(() => {
      const links = [...document.querySelectorAll('main a')].filter((link) => link.checkVisibility());
      const twins = titles.filter((title) => links.filter((link) => link.textContent?.includes(title)).length > 1);
      if (twins.length > 0 && !document.documentElement.dataset.twins) {
        document.documentElement.dataset.twins = twins.join();
      }
    }).observe(document, { subtree: true, childList: true, attributes: true, characterData: true });
  }, titles);

test.describe('filters-count-for-both-lists', () => {
  test('and for the other Work Items, and stay in the address', async ({ page }) => {
    await page.setViewportSize(desktop);
    await answer(page, everything);
    await page.goto('/');
    const [needs, running, rest] = [part(page, 'Needs you'), part(page, 'Running'), part(page, 'Other Work Items')];
    await expectListed(needs, [banner, farewell, names, licence, logo]);
    await expectAll(running, [greeting, review, backup]);
    await openOthers(page);
    await choose(other(page, /state/i), /^closed/i);
    await expectAll(rest, closed);
    // They stand at the top.
    const top = async (shown: Locator) => (await shown.boundingBox())?.y ?? Number.NaN;
    expect(await top(filter(page, 'Repository'))).toBeLessThan(await top(needs));
    expect(await top(filter(page, 'Workflow'))).toBeLessThan(await top(needs));

    await filter(page, 'Repository').selectOption('acme/gadgets');
    await expectListed(needs, [farewell, names]);
    await expectAll(running, [review, backup]);
    await expectListed(rest, [{ reference: 'W-2' }]);
    await expect.poll(() => new URL(page.url()).searchParams.get('repository')).toBe('acme/gadgets');

    await filter(page, 'Workflow').selectOption('audit');
    await expectListed(needs, [names]);
    await expectAll(running, [backup]);
    await expectAll(rest, []);
    await expect.poll(() => new URL(page.url()).searchParams.get('workflow')).toBe('audit');
    expect(new URL(page.url()).pathname).toBe('/');

    // Somebody else opens the same address.
    await page.reload();
    await expectListed(needs, [names]);
    await expectAll(running, [backup]);
    await expect(filter(page, 'Repository')).toHaveValue('acme/gadgets');
    await expect(filter(page, 'Workflow')).toHaveValue('audit');
  });

  test('and offer what only one of the lists has', async ({ page }) => {
    await page.setViewportSize(desktop);
    const guide = { ...review, reference: 'W-26', repository: 'acme/website', workflow: 'publishing' };
    await answer(page, { workItems: [guide], inbox });
    await page.goto('/');
    await expectListed(part(page, 'Needs you'), [banner, farewell, names, licence, logo]);
    // This one is in Human Handoff, so it is no active Work Item.
    await filter(page, 'Repository').selectOption('acme/tools');
    await expectListed(part(page, 'Needs you'), [licence]);
    await expect(part(page, 'Running')).toContainText(nothing);
    await filter(page, 'Repository').selectOption('acme/website');
    await expect(part(page, 'Needs you')).toContainText(nothing);
    await expectAll(part(page, 'Running'), [guide]);
    await expect(filter(page, 'Workflow').getByRole('option', { name: 'publishing' })).toHaveCount(1);
    await expect(filter(page, 'Workflow').getByRole('option', { name: 'audit' })).toHaveCount(1);
  });

  test('but "Only involving me" narrows "Needs you" alone', async ({ page }) => {
    await page.setViewportSize(desktop);
    await answer(page, everything);
    await page.goto('/');
    const [needs, running, rest] = [part(page, 'Needs you'), part(page, 'Running'), part(page, 'Other Work Items')];
    await expectListed(needs, [banner, farewell, names, licence, logo]);
    await openOthers(page);
    await choose(other(page, /state/i), /^closed/i);

    await onlyMine(page).check();
    await expectListed(needs, [farewell, licence]);
    // Those that are hidden still wait, so none of them runs.
    await expectAll(running, [greeting, review, backup]);
    await expectAll(rest, closed);

    await filter(page, 'Repository').selectOption('acme/gadgets');
    await expectListed(needs, [farewell]);
    await expectAll(running, [review, backup]);
    await onlyMine(page).uncheck();
    await expectListed(needs, [farewell, names]);
  });
});

test('filter-does-not-hide-the-count', async ({ page, events }) => {
  await page.setViewportSize(desktop);
  await answer(page, everything);
  await page.goto('/');
  const needs = part(page, 'Needs you');
  await expectListed(needs, [banner, farewell, names, licence, logo]);
  await expectWaiting(page, 5);
  await filter(page, 'Repository').selectOption('acme/tools');
  await expectListed(needs, [licence]);
  await expectWaiting(page, 5);
  await filter(page, 'Workflow').selectOption('audit');
  await expectListed(needs, []);
  await expectWaiting(page, 5);

  await page.goto('/?repository=acme%2Ftools');
  await onlyMine(page).check();
  await expectListed(needs, [licence]);
  await expectWaiting(page, 5);
  // One more waits, which the filters hide.
  await expect.poll(events.open).toBe(1);
  await answer(page, { ...everything, inbox: [...inbox, { work_item: greeting, needed: [asks(1, 'Hello or hi?')] }] });
  events.changed('W-21');
  await expectWaiting(page, 6, { timeout: 10_000 });
  await expectListed(needs, [licence]);
});

test.describe('work-item-stands-in-one-list', () => {
  const slow = { timeout: 10_000 };

  test('whatever its state is', async ({ page }) => {
    // Its question was answered, so nobody has to do anything until its agent goes on.
    const answered = { ...farewell, reference: 'W-27', title: 'Wait for the agent' };
    await watchForTwins(page, [...inbox.map(({ work_item }) => work_item.title), greeting.title, answered.title]);
    await answer(page, { ...everything, workItems: [answered, ...(everything.workItems ?? [])] });
    await page.goto('/');
    await expectListed(part(page, 'Needs you'), [banner, farewell, names, licence, logo]);
    await expectAll(part(page, 'Running'), [answered, greeting, review, backup]);
    await expect(page.locator('html[data-twins]')).toHaveCount(0);
  });

  test('also when it goes from one to the other', async ({ page, events }) => {
    const waits: Schemas['WorkItem'] = { ...greeting, state: 'waiting_for_input', stage_waits: undefined };
    const asked: Schemas['InboxEntry'] = { work_item: waits, needed: [asks(1, 'Hello or hi?')] };
    const chosen: Schemas['InboxEntry'] = { work_item: names, needed: [reported(48, 'Two names are too long.')] };
    const stopped: Schemas['WorkItem'] = { ...names, state: 'human_handoff' };
    await watchForTwins(page, [greeting.title, names.title]);
    await answer(page, { workItems: [greeting, names], inbox: [chosen] });
    await page.goto('/');
    const [needs, running] = [part(page, 'Needs you'), part(page, 'Running')];
    await expectListed(needs, [names]);
    await expectAll(running, [greeting]);
    await expect.poll(events.open).toBe(1);
    await page.evaluate(() => document.documentElement.setAttribute('data-marked', ''));

    // Its agent asks, which leaves nothing that runs.
    await answer(page, { workItems: [waits, names], inbox: [chosen, asked] });
    events.changed('W-21');
    await expectListed(needs, [names, greeting], slow);
    await expect(needs).toContainText('Hello or hi?');
    await expectAll(running, [], slow);
    await expectWaiting(page, 2);

    // Somebody answers, and somebody chooses how the other one goes on.
    const goesOn: Schemas['WorkItem'] = { ...names, state: 'running', active_stage: 'implement' };
    await answer(page, { workItems: [greeting, goesOn] });
    events.changed('W-21', 'W-5');
    await expectListed(needs, [], slow);
    await expectAll(running, [greeting, names], slow);
    await expect(one(running, names)).toContainText('implement', slow);

    // It is not active any more, but waits.
    await answer(page, { workItems: [greeting, stopped], inbox: [{ work_item: stopped, needed: [] }] });
    events.changed('W-5');
    await expectListed(needs, [names], slow);
    await expectAll(running, [greeting], slow);

    await expect(page.locator('html[data-twins]'), 'no Work Item was in both lists meanwhile').toHaveCount(0);
    await expect(page.locator('html[data-marked]'), 'the page was not loaded again').toHaveCount(1);
  });
});

test('other-states-reachable', async ({ page }) => {
  await page.setViewportSize(desktop);
  await answer(page, everything);
  await page.goto('/');
  const rest = part(page, 'Other Work Items');
  await expect(rest).toBeVisible();
  // It opens on request.
  await expect(other(page, /state/i)).toHaveCount(0);
  await expectAll(rest, []);
  await openOthers(page);

  for (const state of [/^closed/i, /^completed/i, /^not started/i, /^cancelled/i, /^dormant/i]) {
    await expect(other(page, /state/i).getByRole('option').filter({ hasText: state })).toHaveCount(1);
  }
  await choose(other(page, /state/i), /^not started/i);
  await expectAll(rest, [{ reference: 'W-13' }]);
  await expect(rest.getByRole('link', { name: 'Explain the menu' })).toHaveAttribute('href', '/work-items/W-13');
  await expect(rest).toContainText('acme/widgets');
  await choose(other(page, /state/i), /^completed/i);
  await expect(one(rest, { reference: 'W-12' })).toBeVisible();
  await expect(one(rest, { reference: 'W-13' })).toHaveCount(0);
  await choose(other(page, /state/i), /^closed/i);
  await expectAll(rest, closed);

  // W-10 is newer than W-9, although its text sorts before that.
  for (const { order, references } of [
    { order: /newest/i, references: ['W-10', 'W-9', 'W-2'] },
    { order: /oldest/i, references: ['W-2', 'W-9', 'W-10'] },
    // Check the links, Name the pages, Sort the lists.
    { order: /title/i, references: ['W-2', 'W-10', 'W-9'] },
  ]) {
    await choose(other(page, /order|sort/i), order);
    await expectListed(
      rest,
      references.map((reference) => ({ reference })),
    );
  }
  await filter(page, 'Repository').selectOption('acme/widgets');
  await expectListed(rest, [{ reference: 'W-10' }, { reference: 'W-9' }]);
});

test('choice-leads-to-its-page, as every button does, and none sends anything', async ({ page }) => {
  await page.setViewportSize(desktop);
  const sent: string[] = [];
  page.on('request', (request) => {
    if (request.method() !== 'GET') {
      sent.push(`${request.method()} ${request.url()}`);
    }
  });
  await answer(page, everything);
  await page.goto('/?repository=acme%2Fgadgets');
  const needs = part(page, 'Needs you');
  await expectListed(needs, [farewell, names]);

  await buttonOf(one(needs, names), names.title).click();
  await expect(page).toHaveURL('/work-items/W-5#actions');
  await expect(page.getByRole('button', { name: 'implement' })).toBeInViewport();
  await page.goBack();
  await expectListed(needs, [farewell, names]);

  await buttonOf(one(needs, farewell), farewell.title).click();
  await expect(page).toHaveURL('/work-items/W-3#R1');
  await expect(page.locator(':target')).toContainText('Which file should it be in?');
  await expect(page.locator(':target')).toBeInViewport();

  await page.goto('/');
  await buttonOf(one(needs, licence), licence.title).click();
  await expect(page).toHaveURL('/work-items/W-4#actions');
  await expect(page.getByRole('button', { name: 'Resume' })).toBeInViewport();

  await page.goto('/');
  await buttonOf(one(needs, logo), logo.title).click();
  await expect(page).toHaveURL(/\/work-items\/W-6(#actions)?$/);
  await expect(page.getByRole('heading', { name: logo.title })).toBeVisible();

  await page.goto('/');
  await one(needs, licence).getByRole('link', { name: licence.title }).click();
  await expect(page).toHaveURL(/\/work-items\/W-4(#|$)/);
  expect(sent).toEqual([]);
});

test.describe('on a phone', () => {
  test.use({ viewport: phone, isMobile: true, hasTouch: true });

  test('the filters are behind one button, and a finger hits every control', async ({ page }) => {
    await answer(page, everything);
    await page.goto('/');
    const [needs, running] = [part(page, 'Needs you'), part(page, 'Running')];
    await expectListed(needs, [banner, farewell, names, licence, logo]);
    await expect(filterButton(page)).toHaveCount(1);
    await expect(filter(page, 'Repository')).toHaveCount(0);
    await expect(filter(page, 'Workflow')).toHaveCount(0);

    const heightOf = async (control: Locator) => Math.round((await control.boundingBox())?.height ?? 0);
    expect(await heightOf(filterButton(page)), 'the button of the filters').toBeGreaterThanOrEqual(44);
    for (const { entry, button } of needed) {
      const { title } = entry.work_item;
      expect(await heightOf(buttonOf(one(needs, entry.work_item), title)), button).toBeGreaterThanOrEqual(44);
    }
    // The words beside a checkbox belong to it.
    const words = needs.locator('label').filter({ hasText: /only involving me/i });
    expect(Math.max(await heightOf(onlyMine(page)), await heightOf(words))).toBeGreaterThanOrEqual(44);
    await openOthers(page);
    for (const name of [/state/i, /order|sort/i]) {
      expect(await heightOf(other(page, name)), `the choice of ${name}`).toBeGreaterThanOrEqual(44);
    }

    await filterButton(page).tap();
    for (const name of ['Repository', 'Workflow'] as const) {
      await expect(filter(page, name)).toBeInViewport({ ratio: 1 });
      expect(await heightOf(filter(page, name)), name).toBeGreaterThanOrEqual(44);
    }
    await expectFits(page);
    await filter(page, 'Repository').selectOption('acme/gadgets');
    await expect.poll(() => new URL(page.url()).searchParams.get('repository')).toBe('acme/gadgets');
    // They may lie over the lists.
    await page.keyboard.press('Escape');
    await expectListed(needs, [farewell, names]);
    await expectAll(running, [review, backup]);
    await expectFits(page);
  });

  test('the menu has no inbox any more', async ({ page }) => {
    await answer(page, everything);
    await page.goto('/');
    await openMenu(page);
    await expectPlaces(page);
    await expectWaiting(page, 5);
  });
});

/** Checks that the navigation leads to these pages and no others. The count stands beside Home. */
const expectPlaces = (page: Page) =>
  expect(navigation(page).getByRole('link').filter({ hasNotText: 'Omnigrex' })).toHaveText([
    'New Work Item',
    /^Home\b/,
    'Usage',
  ]);

test('the navigation has no inbox any more', async ({ page }) => {
  await page.setViewportSize(desktop);
  await answer(page, { ...everything, usage: [] });
  for (const path of ['/', '/usage', '/work-items/W-3']) {
    await page.goto(path);
    await expect(navigation(page)).toBeVisible();
    await expectPlaces(page);
    await expectWaiting(page, 5);
  }
});

test.describe('a list that cannot be read says so and hides no other', () => {
  const reason = 'Omnigrex could not read it.';
  const failing = (page: Page, api: string | RegExp) =>
    page.route(api, (route) => route.fulfill({ status: 500, json: { error: reason } satisfies Schemas['Error'] }));

  for (const { name, api, there, items } of [
    { name: 'Needs you', api: '**/api/inbox*', there: 'Running', items: [greeting, review, backup] },
    {
      name: 'Running',
      api: /\/api\/work-items(\?.*)?$/,
      there: 'Needs you',
      items: inbox.map(({ work_item }) => work_item),
    },
  ] as const) {
    test(name, async ({ page }) => {
      await page.setViewportSize(desktop);
      await answer(page, everything);
      await failing(page, api);
      await page.goto('/');
      await expect(part(page, name).getByRole('alert')).toContainText(reason);
      await expect(part(page, name)).not.toContainText(nothing);
      for (const item of items) {
        await expect(one(part(page, there), item)).toBeVisible();
      }
      await expect(part(page, there).getByRole('alert')).toHaveCount(0);

      await answer(page, everything);
      await part(page, name)
        .getByRole('button', { name: /try again/i })
        .click();
      await expectListed(
        part(page, 'Needs you'),
        inbox.map(({ work_item }) => work_item),
      );
      await expectAll(part(page, 'Running'), [greeting, review, backup]);
      await expect(page.getByRole('alert')).toHaveCount(0);
    });
  }

  test('Other Work Items', async ({ page }) => {
    await page.setViewportSize(desktop);
    await answer(page, everything);
    await failing(page, /\/api\/work-items\?.*state=/);
    await page.goto('/');
    await openOthers(page);
    await choose(other(page, /state/i), /^closed/i);
    await expect(part(page, 'Other Work Items').getByRole('alert')).toContainText(reason);
    await expect(part(page, 'Other Work Items')).not.toContainText(nothing);
    await expectListed(
      part(page, 'Needs you'),
      inbox.map(({ work_item }) => work_item),
    );
    await expectAll(part(page, 'Running'), [greeting, review, backup]);
  });
});
