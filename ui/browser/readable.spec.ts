import type { Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';
import { openReview } from './forms';

// What a person can read in the contents of a page. designSystem.spec.ts covers what is around them.

const logo: Schemas['WorkItem'] = {
  reference: 'W-1',
  title: 'Add a logo',
  repository: 'acme/widgets',
  state: 'idle',
};

/** The contrast of each placeholder in the contents of page with its field, as WCAG defines it. */
const placeholders = (page: Page) =>
  page.evaluate(() => {
    const context = Object.assign(document.createElement('canvas'), { width: 1, height: 1 }).getContext('2d');
    if (!context) {
      throw new Error('there is no canvas to mix the colours on');
    }
    // A colour can be translucent and in any notation, so the browser itself paints them over each other.
    const paint = (colour: string, opacity = 1) => {
      context.globalAlpha = opacity;
      context.fillStyle = colour;
      context.fillRect(0, 0, 1, 1);
      const [red = 0, green = 0, blue = 0] = [...context.getImageData(0, 0, 1, 1).data].map((value) => {
        const share = value / 255;
        return share <= 0.04045 ? share / 12.92 : ((share + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * red + 0.7152 * green + 0.0722 * blue;
    };
    return [...document.querySelectorAll<HTMLInputElement>('main [placeholder]')].map((field) => {
      let behind = paint(matchMedia('(prefers-color-scheme: dark)').matches ? 'black' : 'white');
      const around: Element[] = [];
      for (let box: Element | null = field; box; box = box.parentElement) {
        around.unshift(box);
      }
      for (const box of around) {
        behind = paint(getComputedStyle(box).backgroundColor);
      }
      const { color, opacity } = getComputedStyle(field, '::placeholder');
      const text = paint(color, Number(opacity));
      return {
        text: field.placeholder,
        contrast: (Math.max(text, behind) + 0.05) / (Math.min(text, behind) + 0.05),
      };
    });
  });

for (const colorScheme of ['light', 'dark'] as const) {
  test(`the example in an empty field can be read, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    await answer(page, {
      pages: [{ work_item: logo, timeline: [], plan_revisions: [] }],
      actions: { 'W-1': { actions: [], review_commit: 'a'.repeat(40) } },
    });
    await page.goto('/work-items/W-1');
    await (await openReview(page)).getByRole('button', { name: 'Add a comment on a line' }).click();
    const shown = await placeholders(page);
    expect(shown.map(({ text }) => text)).toEqual(['docs/greeting.md']);
    expect(shown.filter(({ contrast }) => contrast < 4.5)).toEqual([]);
  });
}
