import { existsSync, readdirSync, readFileSync } from 'node:fs';
import type { Page } from '@playwright/test';
import { close, column, commit, declared, filledIn, main, panel, reopen } from './acting';
import { answer, expect, type Schemas } from './api';
import { phone } from './appShell';
import { test } from './events';
import { openReview } from './forms';
import { checkboxLookOf, faintOn, type Look, levelsOn, linesOf, lookOf, lowOn, strangersOn } from './look';
import { ann, desktop, expectFits, minute, omnigrex, pageOf, run, sizes } from './reading';

// Slice D6 of the redesign: every page has the design system, and nothing has the look of the old stylesheet any more
// (RD-1, RD-2, RD-6, RD-10, RD-13; redesign plan sections 3.1 and 5.1). The scenario is no-old-stylesheet-left.
// What a page shows tells it: its colours, its fonts, and whether a control looks like that on Home and in the Review.

const site = 'https://code.example/acme/widgets';
const failing = 'It failed in Omnigrex.';
const tokens = { input_tokens: 1200, output_tokens: 340, cache_read_tokens: 56_000, cache_write_tokens: 78 };
const usage: Schemas['Usage'] = {
  ...tokens,
  cost: '4.2',
  models: [
    { model: 'openai/gpt-6.1-sol', ...tokens, cost: '4.2' },
    { model: 'local/small', ...tokens },
  ],
};
const texts = [
  `See [the guide](${site}/guide) and ![a sketch](${site}/sketch.png), and \`make check\`, and [^1].`,
  '# Steps',
  '1. Write it.\n2. Read it.',
  '- warm\n  - very warm\n- plain',
  '- [x] agreed\n- [ ] written',
  '> Say it in Polish.',
  '```\nmake check\n```',
  '| Part | Colour |\n| --- | --- |\n| Letters | **blue** |',
  'And *then* ~~later~~ now.',
  '---',
  '[^1]: A note.',
].join('\n\n');
const linksInTexts = ['the guide', 'a sketch', '1', '↩'];

const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'running',
  active_stage: 'develop',
  started_at: minute(0),
  usage,
};
const greeting: Schemas['WorkItem'] = {
  reference: 'W-5',
  title: 'Add a greeting',
  repository: 'acme/widgets',
  state: 'not_started',
};
const failures: Schemas['MirrorFailure'][] = [
  {
    part: 'conversation',
    reason: 'it refused the write.',
    advice: 'Let the app write comments.',
    failed_at: minute(1),
  },
  { part: 'work_item', reason: 'it refused the write.', advice: 'Let the app write tickets.', failed_at: minute(2) },
];
const written: Schemas['PlanRevision'][] = [{ reference: 'P1', written_at: minute(3), published: true }];

type Answers = Parameters<typeof answer>[1];

/** What the API answers on all of these pages, unless one of them needs something else. */
const everything: Answers = {
  workItems: [farewell],
  pages: [
    pageOf(farewell, run('develop', { from: 0 }), {
      description: texts,
      stage_usage: [{ stage: 'develop', usage }],
      plan_revisions: written,
    }),
    { work_item: greeting, description: 'Greet everybody.', timeline: [], plan_revisions: [] },
  ],
  plans: { P1: texts },
  actions: { 'W-3': { actions: [close] } },
  starts: { 'W-5': [{ name: 'delivery', admissible: true, key: 'start' }] },
  repositories: { repositories: [{ name: 'acme/widgets' }], mirror_kind: 'Ticket' },
  workflows: { 'acme/widgets': ['delivery'] },
  usage: [{ repository: 'acme/widgets', usage, work_items: [{ reference: 'W-3', title: farewell.title, usage }] }],
};
const ofGreeting = (more: Partial<Schemas['WorkItemPage']>): Answers => ({
  pages: [{ work_item: greeting, description: 'Greet everybody.', timeline: [], plan_revisions: [], ...more }],
});

const refuses = (page: Page, api: string | RegExp) =>
  page.route(api, (route) => route.fulfill({ status: 500, json: { error: failing } satisfies Schemas['Error'] }));

/** Fills in the form for a new Work Item and sends it. */
async function create(page: Page): Promise<void> {
  await main(page).getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await main(page).getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await main(page).getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await main(page)
    .getByRole('checkbox', { name: /Ticket/ })
    .check();
  await main(page).getByRole('button', { name: 'Create Work Item' }).click();
}

/** Opens everything on page that is closed, such as the token counts. */
async function openAll(page: Page): Promise<void> {
  // Before, the page may still load what there is to open.
  await expect(main(page).getByRole('heading', { level: 2 }).first()).toBeVisible();
  const closed = main(page)
    .getByRole('button', { expanded: false })
    .or(main(page).locator('details:not([open]) > summary'));
  for (let left = await closed.count(); left > 0; left--) {
    await closed.first().click();
  }
  await expect(closed).toHaveCount(0);
}

type Shown = {
  what: string;
  path: string;
  /** What the API answers in place of the usual. */
  answers?: Answers;
  /** What fails or comes in another way, before the page is opened. */
  before?: (page: Page) => Promise<unknown>;
  /** What a person does then. */
  reach?: (page: Page) => Promise<unknown>;
  /** What they see in the end. */
  shows: (string | RegExp)[];
  /** The links in a text of a person or an agent, whose lines stay close. */
  within?: string[];
  /** The addresses of the links that leave Omnigrex. */
  leaving?: string[];
};

/** The pages, forms, dialogs, and messages that this slice moves. */
const moved: Shown[] = [
  {
    what: 'the form for a new Work Item',
    path: '/work-items/new',
    reach: async (page) => {
      await main(page).getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
      await main(page).getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
    },
    shows: ['Title', 'Create Work Item', /Create a new Ticket/],
  },
  {
    what: 'the form for a new Work Item without a Workflow that can run',
    path: '/work-items/new',
    before: (page) =>
      page.route('**/api/workflows?*', (route) =>
        route.fulfill({ json: { workflows: [], unreadable: 'delivery.yaml has no stages.' } }),
      ),
    reach: (page) => main(page).getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets'),
    shows: [/delivery\.yaml has no stages/i, 'Create Work Item'],
  },
  {
    what: 'a creation that failed',
    path: '/work-items/new',
    answers: { writes: { '/api/work-items': () => ({ error: failing }) } },
    reach: create,
    shows: [failing, 'may have been created all the same'],
  },
  {
    what: 'a creation of which a part was refused',
    path: '/work-items/new',
    answers: {
      writes: {
        '/api/work-items': () => ({
          accepted: true,
          by: ann,
          reference: 'W-5',
          start: { accepted: false, reason: 'the Code Host cannot be reached.' },
          mirror: { accepted: false, reason: 'no Ticket can be created now.' },
        }),
      },
    },
    reach: create,
    shows: ['was created', 'The Workflow was not started', 'The Ticket was not created'],
  },
  {
    what: 'the form for a new Work Item without its repositories',
    path: '/work-items/new',
    before: (page) => refuses(page, '**/api/repositories'),
    shows: [failing, 'Try again'],
  },
  { what: 'the usage', path: '/usage', reach: openAll, shows: ['acme/widgets', '$4.20', 'local/small', '1,200'] },
  {
    what: 'the usage without any',
    path: '/usage',
    answers: { usage: [] },
    shows: [/no usage/i],
  },
  {
    what: 'the usage that cannot be read',
    path: '/usage',
    before: (page) => refuses(page, '**/api/usage'),
    shows: [failing, 'Try again'],
  },
  {
    what: 'the usage while the connection is lost',
    path: '/usage',
    before: async (page) => {
      await page.clock.install();
      await page.route('**/api/events', (route) => route.abort());
    },
    reach: async (page) => {
      await expect(main(page)).toContainText('acme/widgets');
      await page.clock.runFor(40_000);
    },
    shows: ['This page does not update by itself now.'],
  },
  {
    what: 'a plan revision',
    path: '/work-items/W-3?plan=P1',
    shows: ['the guide', 'make check', 'Letters'],
    within: linksInTexts,
    leaving: ['/guide', '/sketch.png'],
  },
  {
    what: 'a plan revision that does not exist',
    path: '/work-items/W-3?plan=P9',
    shows: ['There is no plan revision P9.'],
  },
  {
    what: 'the form to edit the title and the description',
    path: '/work-items/W-5',
    answers: { writes: { '/api/work-items/W-5/texts': () => ({ accepted: false, reason: 'a title has one line.' }) } },
    reach: async (page) => {
      await main(page).getByRole('button', { name: 'Edit' }).click();
      await main(page).getByRole('textbox', { name: 'Title' }).fill('Say hello');
      await main(page).getByRole('button', { name: 'Save' }).click();
    },
    shows: ['Save', 'Cancel', /a title has one line/i],
  },
  {
    what: 'the form for the Mirroring',
    path: '/work-items/W-5',
    answers: {
      ...ofGreeting({ mirror: { kind: 'Ticket', key: 'mirror' } }),
      writes: { '/api/work-items/W-5/mirror/link': () => ({ accepted: false, reason: 'it belongs to W-4.' }) },
    },
    reach: async (page) => {
      await main(page).getByRole('spinbutton', { name: 'Ticket number' }).fill('7');
      await main(page).getByRole('button', { name: 'Link this Ticket' }).click();
    },
    shows: ['Create a new Ticket', 'Link this Ticket', /it belongs to W-4/i],
  },
  {
    what: 'the form for the Mirroring that cannot be used now',
    path: '/work-items/W-5',
    answers: ofGreeting({ mirror: { kind: 'Ticket', reason: 'W-5 is closed; reopen it first.' } }),
    shows: ['Link this Ticket', 'W-5 is closed; reopen it first.'],
  },
  {
    what: 'the messages about a failed Mirroring',
    path: '/work-items/W-5',
    answers: ofGreeting({
      mirror: { kind: 'Ticket', name: 'Ticket #12', url: `${site}/tickets/12` },
      mirror_failures: failures,
    }),
    shows: ['The conversation is not mirrored', 'Let the app write tickets.', 'Since'],
    leaving: ['/tickets/12'],
  },
  {
    what: 'the page of a Work Item with a working agent, its usage, and the description',
    path: '/work-items/W-3',
    reach: openAll,
    shows: ['bash', '14 of 60', 'the guide', 'In all', '1,200'],
    within: linksInTexts,
    leaving: ['/guide', '/sketch.png'],
  },
  {
    what: 'the page of a Work Item while the connection is lost',
    path: '/work-items/W-5',
    before: async (page) => {
      await page.clock.install();
      await page.route('**/api/events', (route) => route.abort());
    },
    reach: async (page) => {
      await expect(main(page)).toContainText('Add a greeting');
      await page.clock.runFor(40_000);
    },
    shows: ['This page does not update by itself now.'],
  },
];

/** Those that earlier slices moved, of which this one takes the last rules of the old stylesheet away. */
const before: Shown[] = [
  { what: 'Home', path: '/', shows: ['Add a farewell', 'Nothing needs'] },
  {
    what: 'the question whether to close active work',
    path: '/work-items/W-3',
    reach: (page) => column(page).getByRole('button', { name: 'Close', exact: true }).click(),
    shows: ['Close W-3?', 'Keep open', 'Close Work Item'],
    within: linksInTexts,
  },
  { what: 'an address without a Work Item', path: '/work-items/W-9', shows: ['There is no Work Item W-9.', 'Home'] },
];

/** Opens a page and brings it to what it shows. */
async function visit(page: Page, { path, answers, before, reach, shows }: Shown): Promise<void> {
  await answer(page, { ...everything, ...answers });
  await before?.(page);
  await page.goto(path);
  await reach?.(page);
  for (const text of shows) {
    await expect(main(page)).toContainText(text);
  }
  // The mouse changes what it points at.
  await page.mouse.move(0, 0);
}

test.beforeEach(({ events }) => {
  events.runs({
    work_item: 'W-3',
    stage: 'develop',
    tool: { name: 'bash', status: 'running' },
    steps_used: 14,
    step_limit: 60,
  });
});

for (const shown of [...moved, ...before]) {
  test(`no-old-stylesheet-left: ${shown.what}`, async ({ page }) => {
    await visit(page, shown);
    // Also the outline that something in the contents has when a person comes to it with the keyboard.
    await page.keyboard.press('Tab');
    const controls = main(page).locator('a[href], button:enabled').filter({ visible: true });
    if ((await controls.count()) > 0) {
      await controls.first().focus();
    }
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        expect(await strangersOn(page), `what does not have the theme, on a ${size}, ${colorScheme}`).toEqual([]);
      }
    }
  });
}

// Most of this holds today already, and the slice must not lose it.
for (const shown of [...moved, ...before]) {
  test(`a person can read it at any size, light and dark: ${shown.what}`, async ({ page }) => {
    await visit(page, shown);
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      for (const colorScheme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme });
        const { faint, light, texts } = await faintOn(page);
        expect(faint, `the texts with too little contrast on a ${size}, ${colorScheme}`).toEqual([]);
        expect(light, 'whether the text is darker than the page').toBe(colorScheme === 'light');
        expect(texts.length).toBeGreaterThan(4);
      }
      await expectFits(page);
    }
    const levels = await levelsOn(page);
    expect(levels.filter((level) => level === 1)).toEqual([1]);
    for (const [index, level] of levels.entries()) {
      expect(level, `the heading ${index + 1} of the levels ${levels}`).toBeLessThanOrEqual(
        (levels[index - 1] ?? 0) + 1,
      );
    }
    const links = main(page).locator('a[href]').filter({ visible: true });
    const leaving = await links.evaluateAll((all) =>
      all
        .filter((link) => (link as HTMLAnchorElement).origin !== window.location.origin)
        .map((link) => ({ href: (link as HTMLAnchorElement).href, icons: link.querySelectorAll('svg').length })),
    );
    expect(leaving, 'the links that leave Omnigrex, each with its icon').toEqual(
      (shown.leaving ?? []).map((address) => ({ href: `${site}${address}`, icons: 1 })),
    );
  });
}

test.describe('with a finger', () => {
  test.use({ hasTouch: true, isMobile: true });

  for (const shown of [...moved, ...before]) {
    test(`every control is high enough to hit: ${shown.what}`, async ({ page }) => {
      await page.setViewportSize(phone);
      await visit(page, shown);
      expect(await lowOn(page, shown.within), 'upright').toEqual([]);
      // Held sideways, a phone is as wide as a window.
      await page.setViewportSize({ width: phone.height, height: phone.width });
      expect(await lowOn(page, shown.within), 'sideways').toEqual([]);
    });
  }
});

/** The looks of the controls on the pages that have the design system already, by which a person knows them. */
async function known(page: Page): Promise<Record<'button' | 'usual' | 'quiet' | 'line' | 'text' | 'choice', Look>> {
  await answer(page, {
    ...everything,
    pages: [pageOf({ state: 'idle', active_stage: undefined })],
    actions: {
      'W-3': { actions: [declared('polish', { input: 'optional' }), close], review_commit: commit },
    },
  });
  await page.goto('/');
  const repositories = main(page).getByRole('combobox', { name: 'Repository' });
  const filter = main(page).getByRole('button', { name: 'Filter', exact: true });
  await expect(repositories.or(filter)).toBeVisible();
  if (await filter.isVisible()) {
    await filter.click();
  }
  const choice = await lookOf(repositories);
  await page.goto('/work-items/W-3');
  const quiet = await lookOf(panel(page).getByRole('button', { name: 'Add a note' }));
  const dialog = await openReview(page);
  await dialog.getByRole('button', { name: 'Add a comment on a line' }).click();
  await page.mouse.move(0, 0);
  return {
    choice,
    quiet,
    button: await lookOf(dialog.getByRole('button', { name: 'Back' })),
    usual: await lookOf(dialog.getByRole('button', { name: 'Submit the Review' })),
    line: await lookOf(dialog.getByRole('textbox', { name: 'File' })),
    text: await lookOf(dialog.getByRole('textbox', { name: 'Text', exact: true })),
  };
}

for (const { what, texts, lines, choices, buttons } of [
  {
    what: 'the form for a new Work Item',
    lines: ['Title'],
    texts: ['Description'],
    choices: ['Repository', 'Workflow'],
    buttons: ['Create Work Item'],
  },
  {
    what: 'the form to edit the title and the description',
    lines: ['Title'],
    texts: ['Description'],
    choices: [],
    buttons: ['Save', 'Cancel'],
  },
  {
    what: 'the form for the Mirroring',
    lines: ['Ticket number'],
    texts: [],
    choices: [],
    buttons: ['Create a new Ticket', 'Link this Ticket'],
  },
]) {
  test(`no-old-stylesheet-left: a control looks as everywhere else in ${what}`, async ({ page }) => {
    const shown = moved.find((one) => one.what === what) as Shown;
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      const looks = await known(page);
      await visit(page, shown);
      const control = (role: 'textbox' | 'spinbutton' | 'combobox' | 'button', name: string) =>
        main(page).getByRole(role, { name, exact: true });
      for (const name of lines) {
        const line = control('textbox', name).or(control('spinbutton', name));
        expect(await lookOf(line), `the field ${name} on a ${size}`).toEqual(looks.line);
      }
      for (const name of texts) {
        expect(await lookOf(control('textbox', name)), `the field ${name} on a ${size}`).toEqual(looks.text);
      }
      for (const name of choices) {
        const look = await lookOf(control('combobox', name));
        // The filters of Home have no label that a person sees, whose weight a choice may take.
        const { weight, label } = look;
        expect(look, `the choice ${name} on a ${size}`).toEqual({ ...looks.choice, weight, label });
        expect(label, `the label of ${name} on a ${size}`).toBe(looks.line.label);
      }
      for (const name of buttons) {
        expect([looks.button, looks.usual, looks.quiet], `the button ${name} on a ${size}`).toContainEqual(
          await lookOf(control('button', name)),
        );
      }
      // The innermost part of the page that has all of these buttons. That of the Mirroring has a form in it, too.
      const form = buttons
        .reduce(
          (parts, name) => parts.filter({ has: page.getByRole('button', { name, exact: true }) }),
          main(page).locator('form, section'),
        )
        .last();
      await expect(form, `the part with ${buttons.join(' and ')} on a ${size}`).toBeVisible();
      const filled = await filledIn(form);
      expect(filled.length, `the filled buttons on a ${size}: ${filled.join(', ')}`).toBeLessThanOrEqual(1);
    }
  });
}

// The old stylesheet gave these their colours by a class. The words tell the same.
test('a CI that failed or timed out does not have the colour of one that passed', async ({ page }) => {
  const colourOf = async (ci_outcome: Schemas['CIOutcome'], name: string) => {
    await answer(page, { ...everything, pages: [pageOf({ ...farewell, ci_outcome })] });
    await page.goto('/work-items/W-3');
    return (await lookOf(main(page).getByRole('definition').getByText(name, { exact: true }))).colour;
  };
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    const passed = await colourOf('passed', 'Passed');
    expect(await colourOf('failed', 'Failed'), `failed, ${colorScheme}`).not.toBe(passed);
    expect(await colourOf('timed_out', 'Timed out'), `timed out, ${colorScheme}`).not.toBe(passed);
  }
});

test('a write that was refused does not have the line of one that is done', async ({ page }) => {
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    await answer(page, {
      ...everything,
      ...ofGreeting({ mirror: { kind: 'Ticket', key: 'mirror' } }),
      writes: {
        '/api/work-items/W-5/mirror/link': ({ body }) =>
          (body as Schemas['ExistingMirror']).number === 7
            ? { accepted: false, reason: 'it belongs to W-4.' }
            : { accepted: true, by: ann },
      },
    });
    await page.goto('/work-items/W-5');
    const link = async (number: string) => {
      await main(page).getByRole('spinbutton', { name: 'Ticket number' }).fill(number);
      await main(page).getByRole('button', { name: 'Link this Ticket' }).click();
    };
    await link('7');
    const refused = await linesOf(main(page).getByRole('alert').filter({ hasText: 'it belongs to W-4.' }));
    await link('12');
    const done = await linesOf(main(page).getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' }));
    expect(refused.length, `the lines of a refusal, ${colorScheme}`).toBeGreaterThan(0);
    expect(refused, colorScheme).not.toEqual(done);
  }
});

test('no-old-stylesheet-left: the checkbox of the form looks like that on Home', async ({ page }) => {
  await answer(page, everything);
  await page.goto('/');
  const usual = await checkboxLookOf(page.getByRole('checkbox', { name: /involving me/i }));
  await page.goto('/work-items/new');
  expect(await checkboxLookOf(main(page).getByRole('checkbox', { name: /Ticket/ }))).toEqual(usual);
});

for (const [size, viewport] of sizes) {
  test(`no-old-stylesheet-left: the title and the text of each page look and stand alike, on a ${size}`, async ({
    page,
  }) => {
    await page.setViewportSize(viewport);
    await answer(page, everything);
    const title = page.getByRole('heading', { level: 1 });
    const edge = async () => (await title.boundingBox())?.x;
    await page.goto('/');
    const ofHome = await lookOf(title);
    const ofSections = await lookOf(main(page).getByRole('heading', { name: 'Needs you' }));
    await page.goto('/work-items/W-3');
    await expect(title).toHaveText('Add a farewell');
    const ofItem = await lookOf(title);
    const left = await edge();
    await openAll(page);
    const ofText = await lookOf(main(page).getByText('Letters'));

    for (const path of ['/work-items/new', '/usage', '/work-items/W-3?plan=P1']) {
      await page.goto(path);
      await expect(title).not.toHaveText('Add a farewell');
      expect([ofHome, ofItem], `the title of ${path}`).toContainEqual(await lookOf(title));
      expect(await edge(), `where the contents of ${path} begin`).toBe(left);
    }
    expect(await lookOf(main(page).getByText('Letters')), 'a text in Markdown').toEqual(ofText);
    await page.goto('/usage');
    for (const name of ['Repositories', 'Work Items']) {
      expect(await lookOf(main(page).getByRole('heading', { name, exact: true })), name).toEqual(ofSections);
    }
  });
}

test('no-old-stylesheet-left: "All Work Items" is the breadcrumb that the page of a Work Item has', async ({
  page,
}) => {
  await answer(page, everything);
  for (const viewport of [desktop, phone]) {
    await page.setViewportSize(viewport);
    const way = main(page).getByRole('navigation', { name: 'Breadcrumb' });
    const home = way.getByRole('link', { name: 'Home', exact: true });
    await page.goto('/work-items/W-3');
    await expect(way).toHaveText('Home / W-3');
    const [ofWay, ofHome] = [await lookOf(way), await lookOf(home)];
    for (const [path, name] of [
      ['/work-items/new', 'New Work Item'],
      ['/usage', 'Usage'],
    ] as const) {
      await page.goto(path);
      await expect(main(page).getByRole('heading', { name, level: 1 })).toBeVisible();
      await expect(way).toHaveText(`Home / ${name}`);
      await expect(page.getByText('All Work Items')).toHaveCount(0);
      expect(await lookOf(way), `the breadcrumb of ${path}`).toEqual(ofWay);
      expect(await lookOf(home), `the link of ${path}`).toEqual(ofHome);
      await home.click();
      await expect(page).toHaveURL('/');
    }
  }
});

// A page cannot tell that a file is left which nothing uses, or a class which does nothing.
test('no-old-stylesheet-left: nor its files, nor the class for the pages without it', () => {
  const source = new URL('../src/', import.meta.url);
  expect(['style.css', 'starting/starting.css'].filter((file) => existsSync(new URL(file, source)))).toEqual([]);
  const naming = readdirSync(source, { recursive: true, encoding: 'utf8' })
    .filter((file) => /\.(css|tsx?)$/.test(file))
    .filter((file) => /\bredesigned\b/.test(readFileSync(new URL(file, source), 'utf8')));
  expect(naming, 'the files with the class "redesigned"').toEqual([]);
});

// The old stylesheet gives a text in Markdown its form, and the reset takes that from each element without a rule.
for (const { what, path } of [
  { what: 'a description', path: '/work-items/W-3' },
  { what: 'a plan', path: '/work-items/W-3?plan=P1' },
]) {
  test(`a text in Markdown keeps its form in ${what}`, async ({ page }) => {
    await visit(page, { what, path, reach: openAll, shows: ['Letters'] });
    const css = (text: string, property: string) =>
      main(page)
        .getByText(text, { exact: true })
        .first()
        .evaluate((element, property) => getComputedStyle(element).getPropertyValue(property), property);
    const number = async (text: string, property: string) => Number.parseFloat(await css(text, property));
    const box = async (text: string) => {
      const found = await main(page).getByText(text, { exact: true }).first().boundingBox();
      return found ?? { x: 0, y: 0, width: 0, height: 0 };
    };
    expect(await css('Write it.', 'list-style-type'), 'the numbers of a list').toBe('decimal');
    expect(await css('plain', 'list-style-type'), 'the bullets of a list').toBe('disc');
    // A nested list and a quote stand further in than the text.
    expect((await box('very warm')).x).toBeGreaterThan((await box('plain')).x + 8);
    expect((await box('Say it in Polish.')).x).toBeGreaterThan((await box('Steps')).x + 8);
    expect(await number('Steps', 'font-weight'), 'a heading').toBeGreaterThanOrEqual(600);
    expect(await number('blue', 'font-weight'), 'a strong word').toBeGreaterThanOrEqual(600);
    expect(await css('then', 'font-style')).toBe('italic');
    expect(await css('later', 'text-decoration-line')).toBe('line-through');
    // Paragraphs and what is between them do not stick to each other.
    const [quote, heading, first] = [await box('Say it in Polish.'), await box('Steps'), await box('Write it.')];
    expect(first.y - (heading.y + heading.height), 'the gap below a heading').toBeGreaterThanOrEqual(4);
    expect(quote.y - ((await box('written')).y + (await box('written')).height)).toBeGreaterThanOrEqual(4);
    const cell = main(page).getByRole('cell', { name: 'Letters' });
    const padded = await cell.evaluate((element) => {
      const { borderTopWidth, borderBottomWidth, paddingLeft } = getComputedStyle(element);
      return {
        lines: Number.parseFloat(borderTopWidth) + Number.parseFloat(borderBottomWidth),
        room: Number.parseFloat(paddingLeft),
      };
    });
    expect(padded.lines, 'the lines of a table').toBeGreaterThan(0);
    expect(padded.room, 'the room in a cell').toBeGreaterThanOrEqual(4);
    // Its colour alone would not tell a link in a sentence from the words around it.
    expect(
      await main(page)
        .getByRole('link', { name: 'the guide' })
        .evaluate((link) => getComputedStyle(link).textDecorationLine),
    ).toBe('underline');
  });
}

const word = (name: string) => `${name}_${'with_a_long_name_'.repeat(8)}end`;
const repository = `acme/${word('widgets')}`;
const long: Schemas['Usage'] = {
  ...tokens,
  cost: '1234567.8',
  models: [
    { model: 'openai/gpt-6.1-sol', ...tokens, cost: '1234567.8' },
    { model: `local/${word('model')}`, ...tokens },
  ],
};
const longNames: Answers = {
  pages: [
    {
      work_item: { ...greeting, title: word('title'), repository, workflow: word('workflow'), usage: long },
      description: word('description'),
      timeline: [{ kind: 'message', at: minute(0), author: omnigrex, text: word('text') }],
      plan_revisions: written,
      stage_usage: [{ stage: word('stage'), usage: long }],
      mirror: { kind: 'Ticket', key: 'mirror' },
      mirror_failures: failures.map((failure) => ({ ...failure, reason: word('refusal') })),
    },
  ],
  actions: { 'W-5': { actions: [reopen] } },
  repositories: { repositories: [{ name: repository }], mirror_kind: 'Ticket' },
  workflows: { [repository]: [word('workflow')] },
  usage: [{ repository, usage: long, work_items: [{ reference: 'W-5', title: word('title'), usage: long }] }],
  plans: { P1: `# ${word('plan')}\n\n${word('text')}` },
  writes: { '/api/work-items': () => ({ error: word('failure') }) },
};
const pagesWithLongNames: Shown[] = [
  {
    what: 'the form for a new Work Item',
    path: '/work-items/new',
    reach: async (page) => {
      await main(page).getByRole('textbox', { name: 'Title' }).fill(word('title'));
      await main(page).getByRole('combobox', { name: 'Repository' }).selectOption(repository);
      await main(page).getByRole('combobox', { name: 'Workflow' }).selectOption(word('workflow'));
      await main(page).getByRole('button', { name: 'Create Work Item' }).click();
    },
    shows: [word('failure')],
  },
  { what: 'the usage', path: '/usage', reach: openAll, shows: [word('title'), word('model')] },
  { what: 'a plan revision', path: '/work-items/W-5?plan=P1', shows: [word('plan')] },
  {
    what: 'the forms on the page of a Work Item',
    path: '/work-items/W-5',
    reach: async (page) => {
      await main(page).getByRole('button', { name: 'Edit' }).click();
      await openAll(page);
    },
    shows: [word('refusal'), 'Save', 'Link this Ticket', word('stage')],
  },
];
for (const shown of pagesWithLongNames) {
  test(`long names do not make the page scroll sideways: ${shown.what}`, async ({ page }) => {
    await visit(page, { ...shown, answers: longNames });
    for (const width of [320, phone.width, 768, 1024, desktop.width]) {
      await page.setViewportSize({ width, height: 900 });
      const needed = await page.evaluate(() => document.documentElement.scrollWidth);
      expect(needed, `what the page needs of ${width} pixels`).toBeLessThanOrEqual(width);
    }
  });
}
