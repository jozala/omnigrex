import type { Locator, Page } from '@playwright/test';
import { expect, type Schemas } from './api';
import { phone } from './appShell';

// What the tests of reading a Work Item share: its example, and what a person sees of a text.

export const desktop = { width: 1440, height: 900 };
export const sizes = Object.entries({ desktop, phone });

export const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
export const writer: Schemas['Author'] = { kind: 'agent', name: 'writer' };
export const omnigrex: Schemas['Author'] = { kind: 'omnigrex', name: 'Omnigrex' };

/** The time so many minutes after the work of the example began. */
export const minute = (minutes: number) => new Date(Date.UTC(2026, 11, 20, 9, 0) + minutes * 60_000).toISOString();

/** Words that a test can tell apart, such as `note1 note2 note3`. */
export const words = (name: string, count: number, from = 1) =>
  Array.from({ length: count }, (_, index) => `${name}${from + index}`).join(' ');

/** A text of 150 words in three paragraphs, of which the first has more than two lines at any width. */
export const long = (name: string) => [words(name, 120), words(name, 20, 121), words(name, 10, 141)].join('\n\n');

/** What the timeline has of one run of a Stage, which goes on while `to` is missing. */
export function run(
  stage: string,
  {
    from,
    to,
    outcome,
    outcome_kind,
    text,
  }: {
    from: number;
    to?: number;
    outcome?: string;
    outcome_kind?: string;
    text?: string;
  },
): Schemas['TimelineEntry'][] {
  const entries: Schemas['TimelineEntry'][] = [{ kind: 'stage_started', at: minute(from), stage }];
  if (to !== undefined && outcome !== undefined) {
    // What Omnigrex decides itself, such as the outcome of checks, comes without a text.
    entries.push({
      kind: 'outcome',
      at: minute(to),
      author: text ? writer : omnigrex,
      stage,
      outcome,
      outcome_kind,
      text,
    });
  }
  if (to !== undefined) {
    entries.push({ kind: 'stage_ended', at: minute(to), stage });
  }
  return entries;
}

export const attempt = (number: number, at: number): Schemas['TimelineEntry'] => ({
  kind: 'attempt_started',
  at: minute(at),
  attempt: number,
});

export const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'running',
  started_at: minute(0),
};

export const pageOf = (
  work_item: Partial<Schemas['WorkItem']>,
  timeline: Schemas['TimelineEntry'][] = [],
  more: Partial<Schemas['WorkItemPage']> = {},
): Schemas['WorkItemPage'] => ({ work_item: { ...farewell, ...work_item }, timeline, plan_revisions: [], ...more });

export const timelineOf = (page: Page) => page.getByRole('region', { name: 'Timeline' });

/** The entries of the timeline for the runs of stage, which are articles like every other entry. The text of a Human Handoff may name the Stage, too. */
export const rowsOf = (page: Page, stage: string) =>
  timelineOf(page)
    .getByRole('article')
    .filter({ hasText: stage })
    .filter({ hasNotText: /human handoff/i });

/** What opens and closes something within, and says to a screen reader whether it is open. */
export const toggleIn = (within: Page | Locator) =>
  within
    .getByRole('button', { expanded: false })
    .or(within.getByRole('button', { expanded: true }))
    .or(within.locator('summary'));

/**
 * The lines of text that a person sees in within, from top to bottom, also below the window. A text that is cut off is in
 * the document as a whole, so each word counts only where nothing around it hides it.
 */
export const linesSeen = (within: Locator): Promise<string[]> =>
  within.evaluate((element) => {
    const lines: { middle: number; words: string[] }[] = [];
    const nodes = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
    for (let node = nodes.nextNode(); node; node = nodes.nextNode()) {
      if (!node.parentElement?.checkVisibility({ visibilityProperty: true, opacityProperty: true })) {
        continue;
      }
      const cuts: DOMRect[] = [];
      for (let box: Element | null = node.parentElement; box && box !== document.body; box = box.parentElement) {
        if (getComputedStyle(box).overflow !== 'visible') {
          cuts.push(box.getBoundingClientRect());
        }
      }
      for (const word of (node.textContent ?? '').matchAll(/\S+/g)) {
        const range = document.createRange();
        range.setStart(node, word.index);
        range.setEnd(node, word.index + word[0].length);
        const { left, top, width, height } = range.getBoundingClientRect();
        const [across, middle] = [left + width / 2, top + height / 2];
        const cut = (box: DOMRect) =>
          across < box.left || across > box.right || middle < box.top || middle > box.bottom;
        if (width === 0 || cuts.some(cut)) {
          continue;
        }
        const line = lines.find((other) => Math.abs(other.middle - middle) < height / 2);
        if (line) {
          line.words.push(word[0]);
        } else {
          lines.push({ middle, words: [word[0]] });
        }
      }
    }
    return lines.sort((one, other) => one.middle - other.middle).map(({ words }) => words.join(' '));
  });

/** Which of the words of the text called name a person sees in within, and on how many lines. */
async function seenOf(within: Locator, name: string): Promise<{ lines: number; words: string[] }> {
  const lines = (await linesSeen(within))
    .map((line) => line.split(' ').filter((word) => word.startsWith(name) && /^\d+$/.test(word.slice(name.length))))
    .filter((found) => found.length > 0);
  return { lines: lines.length, words: lines.flat() };
}

/** Checks that a person sees all of the text long(name) in within, and nothing of it twice. */
export const expectWhole = (within: Locator, name: string) =>
  expect
    .poll(async () => (await seenOf(within, name)).words, `the words of ${name} that a person sees`)
    .toEqual(words(name, 150).split(' '));

/** Checks that a person sees only the first lines of the text long(name) in within. */
export const expectOnlyLines = (within: Locator, name: string, lines: number) =>
  expect
    .poll(async () => {
      const seen = await seenOf(within, name);
      return { lines: seen.lines, first: seen.words[0], last: seen.words.includes(`${name}150`) };
    }, `the lines of ${name} that a person sees`)
    .toEqual({ lines, first: `${name}1`, last: false });

/** Checks that page is not wider than its window. */
export const expectFits = async (page: Page) =>
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth),
    'how much wider the page is than its window',
  ).toBeLessThanOrEqual(0);

/** Where on the document the visible elements of locator stand. */
export const placesOf = (locator: Locator) =>
  locator.evaluateAll((elements) =>
    elements
      .filter((element) => element.checkVisibility())
      .map((element) => {
        const { left, right, top, bottom } = element.getBoundingClientRect();
        return { left, right, top: top + window.scrollY, bottom: bottom + window.scrollY };
      }),
  );

/**
 * The parts of the tables of page that have another `display` than the browser gives them, and no role of their own. Some
 * browsers take such a part from the table for a screen reader. Chromium does not, so its accessibility tree shows nothing.
 */
export const withoutRoles = (page: Page) =>
  page.getByRole('main').evaluate((main) => {
    const usual: Record<string, [display: string, role: string]> = {
      table: ['table', 'table'],
      thead: ['table-header-group', 'rowgroup'],
      tbody: ['table-row-group', 'rowgroup'],
      tr: ['table-row', 'row'],
      th: ['table-cell', 'columnheader'],
      td: ['table-cell', 'cell'],
    };
    return [...main.querySelectorAll(Object.keys(usual).join())].flatMap((element) => {
      const name = element.localName;
      const [display, role] = usual[name] ?? [];
      const needed = element.matches('[scope=row]') ? 'rowheader' : role;
      return getComputedStyle(element).display === display || element.getAttribute('role') === needed
        ? []
        : [`${name} "${element.textContent?.slice(0, 20)}"`];
    });
  });
