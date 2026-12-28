import type { Locator, Page } from '@playwright/test';
import { main } from './acting';
import { answer, expect, type Schemas, test } from './api';
import { expectFits, minute, pageOf, sizes } from './reading';

// Slice D6 of the redesign: the page of a plan revision, which keeps its own page in the new layout (RD-2; redesign plan
// section 3.5). A plan is read-only, as M9 has it (UI-Q7).

const revisions: Schemas['PlanRevision'][] = [
  { reference: 'P1', written_at: minute(0), published: true },
  { reference: 'P2', written_at: minute(3 * 24 * 60), published: false },
];
const line = `const colours = [${Array.from({ length: 60 }, (_, index) => `'colour-${index}'`).join(', ')}];`;
const path = `internal/${'a_directory_with_a_long_name/'.repeat(12)}file.go`;
const row = (cell: (column: number) => string) =>
  `| ${Array.from({ length: 14 }, (_, column) => cell(column)).join(' | ')} |`;
const plan = [
  '# Colours',
  'Each part gets one.',
  '## Steps',
  `1. Change ${path}`,
  `2. Look at \`${path}\``,
  `\`\`\`js\n${line}\n\`\`\``,
  [row((column) => `Part-${column}`), row(() => '---'), row((column) => `unbreakable-${column}`)].join('\n'),
  'The last step.',
].join('\n\n');

const shows = (page: Page) =>
  answer(page, { pages: [pageOf({}, [], { plan_revisions: revisions })], plans: { P1: plan, P2: plan } });

for (const [size, viewport] of sizes) {
  test(`the page of a plan revision says which it is, when it was written, and whether it was published, on a ${size}`, async ({
    page,
  }) => {
    await page.setViewportSize(viewport);
    const writes = await shows(page);
    for (const { reference, day, published } of [
      { reference: 'P1', day: 20, published: true },
      { reference: 'P2', day: 23, published: false },
    ]) {
      await page.goto(`/work-items/W-3?plan=${reference}`);
      const heading = main(page).getByRole('heading', { level: 1 });
      await expect(heading).toContainText(reference);
      await expect(main(page)).toContainText('The last step.');
      // The date is written in the language of the person, which is English here.
      const written = main(page).getByText(new RegExp(`\\bDec(ember)? ${day}\\b|\\b${day} Dec|\\b12/${day}/`));
      await expect(written.first(), 'when it was written').toBeVisible();
      // One that was not published may say so, or nothing of it.
      const saying = main(page).getByText(/(?<!not )(?<!un)published/i);
      await expect.poll(async () => (await saying.filter({ visible: true }).count()) > 0).toBe(published);

      // All of that and the way back stand above the text.
      const text = (await main(page).getByText('Each part gets one.').boundingBox())?.y ?? 0;
      const back = main(page).getByRole('link', { name: /W-3/ }).first();
      await expect(back, 'the way back to its Work Item').toBeVisible();
      for (const above of [heading, written.first(), back]) {
        expect((await above.boundingBox())?.y).toBeLessThan(text);
      }
      await back.click();
      await expect(page).toHaveURL(/\/work-items\/W-3(#.*)?$/);
      await expect(main(page).getByRole('heading', { name: 'Add a farewell', level: 1 })).toBeVisible();
    }
    expect(writes).toEqual([]);
  });

  // This holds today already, by rules of the old stylesheet, and the slice must not lose it.
  test(`long lines, code, and tables of a plan scroll in themselves, and not the page, on a ${size}`, async ({
    page,
  }) => {
    await page.setViewportSize(viewport);
    await shows(page);
    await page.goto('/work-items/W-3?plan=P1');
    await expect(main(page).getByText('The last step.')).toBeVisible();
    await expectFits(page);
    const last = (within: Locator, text: string) => within.getByText(text).last();
    for (const [what, end] of [
      ['the code', last(main(page), "'colour-59'")],
      ['the table', main(page).getByRole('cell', { name: 'unbreakable-13' })],
    ] as const) {
      const scrolled = await end.evaluate((element) => {
        for (let box: Element | null = element; box && box !== document.body; box = box.parentElement) {
          const { overflowX } = getComputedStyle(box);
          if (/auto|scroll/.test(overflowX) && box.scrollWidth > box.clientWidth) {
            box.scrollLeft = box.scrollWidth;
            const { left, right } = box.getBoundingClientRect();
            return { moved: box.scrollLeft > 0, inside: left >= 0 && right <= window.innerWidth };
          }
        }
        return undefined;
      });
      expect(scrolled, `how ${what} scrolls`).toEqual({ moved: true, inside: true });
    }
    // A long word in a line breaks, so that all of it can be read.
    for (const item of await main(page).getByRole('listitem').all()) {
      const box = await item.boundingBox();
      expect((box?.x ?? 0) + (box?.width ?? Number.POSITIVE_INFINITY)).toBeLessThanOrEqual(viewport.width);
      expect(await item.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(0);
    }
  });
}

test('a plan can be read when nothing else of its Work Item can', async ({ page }) => {
  await shows(page);
  await page.route('**/api/work-items/W-3', (route) =>
    route.fulfill({ status: 500, json: { error: 'It failed in Omnigrex.' } satisfies Schemas['Error'] }),
  );
  await page.goto('/work-items/W-3?plan=P1');
  await expect(main(page).getByText('The last step.')).toBeVisible();
  await expect(main(page).getByRole('heading', { level: 1 })).toContainText('P1');
  await expect(main(page).getByRole('link', { name: /W-3/ }).first()).toBeVisible();
});
