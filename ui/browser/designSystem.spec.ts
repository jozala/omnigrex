import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';
import { expectWaiting, navigation, openMenu, phone, seen } from './appShell';

// Slice D1 of the redesign, what the design system gives every page (RD-1, RD-6, RD-10, RD-13; redesign plan section
// 3.1). How it looks is reviewed on screenshots.

const at = '2026-12-20T09:00:00Z';
const site = 'https://code.example/acme/widgets';
const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };
const tokens = { input_tokens: 1200, output_tokens: 340, cache_read_tokens: 0, cache_write_tokens: 0 };
const usage: Schemas['Usage'] = { ...tokens, cost: '4.2', models: [{ model: 'openai/gpt-6.1-sol', ...tokens }] };
const texts = `See [the guide](${site}/guide) and ![a sketch](${site}/sketch.png), and [^1].\n\n[^1]: A note.`;

const workItem = (
  item: Pick<Schemas['WorkItem'], 'reference' | 'title' | 'state'> & Partial<Schemas['WorkItem']>,
): Schemas['WorkItem'] => ({ repository: 'acme/widgets', workflow: 'delivery', ...item });

const pageOf = (
  work_item: Schemas['WorkItem'],
  more: Partial<Schemas['WorkItemPage']> = {},
): Schemas['WorkItemPage'] => ({ work_item, timeline: [], plan_revisions: [], ...more });

const round: Schemas['TimelineEntry'] = {
  kind: 'question_round',
  at,
  author: developer,
  reference: 'R1',
  open: true,
  questions: [
    { id: 'tone', text: 'Which tone?', options: [{ id: 'warm', label: 'Warm' }], recommended: 'warm' },
    { id: 'file', text: 'Which file?' },
  ],
};
const handoff: Schemas['TimelineEntry'] = {
  kind: 'human_handoff',
  at,
  author: { kind: 'omnigrex', name: 'Omnigrex' },
  attempt: 1,
  cause: 'The agent needs a human decision.',
  text: texts,
};
const remark: Schemas['TimelineEntry'] = {
  kind: 'message',
  at,
  author: { kind: 'code_host_user', name: 'bob' },
  text: 'Name it farewell.txt.',
  url: `${site}/issues/5#comment-1`,
};
const proposal = { name: 'Pull Request #7', url: `${site}/pull/7` };

const farewell = workItem({ reference: 'W-3', title: 'Add a farewell', state: 'waiting_for_input' });
const licence = workItem({
  reference: 'W-4',
  title: 'Add a licence',
  state: 'human_handoff',
  change_proposal: proposal,
});
const banner = workItem({ reference: 'W-6', title: 'Add a banner', state: 'completed', change_proposal: proposal });
const names = workItem({
  reference: 'W-5',
  title: 'Look at the names',
  state: 'running',
  active_stage: 'develop',
  change_proposal: proposal,
  ci_outcome: 'failed',
  started_at: at,
  usage,
});

/** A Work Item in each state, and what a person finds on its page. */
const pages: { page: Schemas['WorkItemPage']; shown: string }[] = [
  {
    page: pageOf(workItem({ reference: 'W-1', title: 'Add a logo', state: 'not_started' }), {
      description: texts,
      mirror: { kind: 'Ticket', name: 'Ticket #12', url: `${site}/tickets/12` },
    }),
    shown: 'Start a Workflow',
  },
  {
    page: pageOf(workItem({ reference: 'W-2', title: 'Look at the docs', state: 'idle' }), {
      plan_revisions: [{ reference: 'P1', written_at: at, published: true }],
    }),
    shown: 'polish',
  },
  { page: pageOf(farewell, { timeline: [remark, round] }), shown: 'Which tone?' },
  { page: pageOf(licence, { timeline: [handoff] }), shown: 'Resume' },
  { page: pageOf(names, { stage_usage: [{ stage: 'develop', usage }] }), shown: '$4.20' },
  { page: pageOf(banner, { after_merge: 'closes' }), shown: 'Submit the Review' },
  { page: pageOf(workItem({ reference: 'W-7', title: 'Add a map', state: 'closed' })), shown: 'Reopen' },
];

const everything: Parameters<typeof answer>[1] = {
  workItems: pages.map(({ page }) => page.work_item),
  pages: pages.map(({ page }) => page),
  plans: { P1: texts },
  inbox: [
    { work_item: farewell, needed: [round] },
    { work_item: licence, needed: [handoff] },
    { work_item: banner, needed: [] },
  ],
  actions: {
    'W-2': { actions: [{ kind: 'declared', name: 'polish', input: 'required', admissible: true, key: 'polish' }] },
    'W-4': { actions: [{ kind: 'resume', input: 'optional', admissible: true, key: 'resume' }] },
    'W-5': { unreachable: 'The Code Host cannot be reached.' },
    'W-6': { actions: [], review_commit: 'a'.repeat(40) },
    'W-7': { actions: [{ kind: 'reopen', admissible: true, key: 'reopen' }] },
  },
  starts: { 'W-1': [{ name: 'delivery', admissible: true, key: 'start' }] },
  repositories: { repositories: [{ name: 'acme/widgets' }], mirror_kind: 'Ticket' },
  workflows: { 'acme/widgets': ['delivery'] },
  usage: [{ repository: 'acme/widgets', usage, work_items: [{ reference: 'W-5', title: names.title, usage }] }],
};

/** The families of the fonts that the page loaded, and that of its text. */
const fontsOf = (page: Page) =>
  page.evaluate(async () => {
    await document.fonts.ready;
    return {
      loaded: [...document.fonts].filter(({ status }) => status === 'loaded').map(({ family }) => family),
      used: getComputedStyle(document.querySelector('h1') ?? document.body).fontFamily,
    };
  });

for (const colorScheme of ['light', 'dark'] as const) {
  for (const viewport of [{ width: 1440, height: 900 }, phone]) {
    // The test of api.ts fails when anything on the way breaks the policy.
    test(`no-policy-violation-on-any-page, ${viewport.width} wide and ${colorScheme}`, async ({ page }) => {
      const fonts: string[] = [];
      page.on('response', (response) => {
        if (response.request().resourceType() === 'font' && response.ok()) {
          fonts.push(new URL(response.url()).origin);
        }
      });
      await page.emulateMedia({ colorScheme });
      await page.setViewportSize(viewport);
      await answer(page, everything);
      const visit = async (path: string, shown: string) => {
        await page.goto(path);
        await expect(page.getByRole('main'), path).toContainText(shown);
        if (viewport === phone) {
          await openMenu(page);
        }
        for (const name of ['Home', 'Inbox', 'Usage', 'New Work Item']) {
          await expect(navigation(page).getByRole('link', { name }), `${name} on ${path}`).toBeVisible();
        }
        const { loaded, used } = await fontsOf(page);
        expect(loaded.join(), `the fonts that ${path} loaded`).toMatch(/\bInter\b/);
        expect(used, `the font of ${path}`).toMatch(/^["']?Inter\b/);
      };

      for (const { path, shown } of [
        { path: '/', shown: names.title },
        { path: '/?state=dormant', shown: 'No Work Item matches these filters' },
        { path: '/inbox', shown: farewell.title },
        ...pages.map(({ page, shown }) => ({ path: `/work-items/${page.work_item.reference}`, shown })),
        { path: '/work-items/W-2?plan=P1', shown: 'the guide' },
        { path: '/work-items/new', shown: 'Create Work Item' },
        { path: '/usage', shown: 'acme/widgets' },
        { path: '/work-items/W-9', shown: 'There is no Work Item W-9.' },
        { path: '/work-items/W-2?plan=P9', shown: 'There is no plan revision P9.' },
      ]) {
        await visit(path, shown);
      }
      await page.route('**/api/usage', (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));
      await visit('/usage', 'It failed.');
      expect([...new Set(fonts)], 'where the fonts came from').toEqual([new URL(page.url()).origin]);
    });
  }

  test(`the navigation can be read, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    await answer(page, everything);
    for (const viewport of [{ width: 1440, height: 900 }, phone]) {
      await page.setViewportSize(viewport);
      for (const path of ['/', '/usage']) {
        await page.goto(path);
        if (viewport === phone) {
          await openMenu(page);
        }
        await expectWaiting(page, 3);
        await expect(seen(page, 'Ann Nowak')).toBeVisible();
        const { texts, light } = await contrasts(page);
        const measured = texts.map(({ text }) => text).join(' ');
        for (const text of ['Home', '3', 'Usage', 'New Work Item', 'Ann Nowak']) {
          expect(measured).toContain(text);
        }
        expect(
          texts.filter(({ contrast }) => contrast < 4.5),
          `the texts on ${path} at ${viewport.width} with too little contrast`,
        ).toEqual([]);
        expect(light, 'whether the text is darker than the page').toBe(colorScheme === 'light');
      }
    }
  });
}

/** The contrast of each text that page shows outside of its own content, as WCAG defines it, and whether the page is light. */
const contrasts = (page: Page) =>
  page.evaluate(() => {
    const canvas = document.createElement('canvas');
    canvas.width = 1;
    canvas.height = 1;
    const context = canvas.getContext('2d', { willReadFrequently: true });
    if (!context) {
      throw new Error('there is no canvas to mix the colours on');
    }
    // A colour can be translucent and in any notation, so the browser itself paints them over each other.
    const paint = (colour: string, opacity = 1) => {
      context.globalAlpha = opacity;
      context.fillStyle = colour;
      context.fillRect(0, 0, 1, 1);
    };
    const luminance = () => {
      const [red = 0, green = 0, blue = 0] = [...context.getImageData(0, 0, 1, 1).data].map((value) => {
        const share = value / 255;
        return share <= 0.04045 ? share / 12.92 : ((share + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
    };
    const measure = (element: Element) => {
      const around: Element[] = [];
      for (let box: Element | null = element; box; box = box.parentElement) {
        around.unshift(box);
      }
      paint(matchMedia('(prefers-color-scheme: dark)').matches ? 'black' : 'white');
      let opacity = 1;
      for (const box of around) {
        const style = getComputedStyle(box);
        opacity *= Number(style.opacity);
        paint(style.backgroundColor, opacity);
      }
      const behind = luminance();
      paint(getComputedStyle(element).color, opacity);
      const text = luminance();
      return { contrast: (Math.max(text, behind) + 0.05) / (Math.min(text, behind) + 0.05), light: behind > text };
    };
    const texts = [...document.querySelectorAll('body *:not(main, main *)')]
      .filter((element) => element.checkVisibility())
      .map((element) => ({
        element,
        text: [...element.childNodes]
          .filter((node) => node.nodeType === Node.TEXT_NODE)
          .map((node) => node.textContent?.trim())
          .join(''),
      }))
      .filter(({ text }) => text !== '')
      .map(({ element, text }) => ({ text, contrast: measure(element).contrast }));
    return { texts, light: measure(document.body).light };
  });

test('a link that leaves Omnigrex says so with one icon and in words, and no other link does', async ({ page }) => {
  const addressesOf = (links: Locator) =>
    links.evaluateAll((all) => all.map((link) => (link as HTMLAnchorElement).href));
  const words = /leaves Omnigrex|external|outside|another (site|page)/i;
  const links = page.getByRole('link');
  const saying = links.and(page.getByRole('link', { name: words }).or(page.getByRole('link', { description: words })));

  await answer(page, everything);
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  const icons = new Set<string | undefined>();
  for (const { path, leaving } of [
    { path: '/', leaving: ['/pull/7'] },
    { path: '/inbox', leaving: ['/pull/7', '/guide', '/sketch.png'] },
    { path: '/work-items/W-1', leaving: ['/guide', '/sketch.png', '/tickets/12'] },
    { path: '/work-items/W-3', leaving: ['/issues/5#comment-1'] },
    { path: '/work-items/W-4', leaving: ['/pull/7', '/guide', '/sketch.png'] },
    { path: '/work-items/W-6', leaving: ['/pull/7'] },
    { path: '/work-items/W-2?plan=P1', leaving: ['/guide', '/sketch.png'] },
  ]) {
    await page.goto(path);
    for (const address of leaving) {
      await expect(page.locator(`a[href="${site}${address}"]`).first(), `${address} on ${path}`).toBeVisible();
    }
    const outside = (await addressesOf(links)).filter((address) => !address.startsWith(origin));
    expect(await addressesOf(saying), `the links on ${path} that say that they leave Omnigrex`).toEqual(outside);
    const drawn = await saying.evaluateAll((all) =>
      all.map((link) => [...link.querySelectorAll('svg')].map(({ innerHTML }) => innerHTML).join()),
    );
    for (const icon of drawn) {
      icons.add(icon);
    }
  }
  expect([...icons], 'the icons of these links').toEqual([expect.stringMatching(/./)]);
});
