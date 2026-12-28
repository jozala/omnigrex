import type { Locator, Page } from '@playwright/test';
import { contrasts } from './contrast';

// How a page looks, which tells whether it has the design system (docs/contributors/ui-design-system.md) or something of
// the stylesheet from before it.

/** Waits until nothing changes its colour or its place any more, such as after the page went from light to dark. */
const settled = (page: Page) =>
  page.evaluate(async () => {
    await Promise.allSettled(document.getAnimations().map(({ finished }) => finished));
  });

/** How the element of locator looks, apart from its width, which its place decides, and the height of a longer text. */
export async function lookOf(locator: Locator) {
  await settled(locator.page());
  return locator.evaluate((element) => {
    const of = getComputedStyle(element);
    const label = 'labels' in element && (element.labels as NodeListOf<Element>)[0];
    const named = label ? getComputedStyle(label) : undefined;
    return {
      font: `${of.fontFamily} ${of.fontSize}`,
      weight: of.fontWeight,
      colour: of.color,
      background: of.backgroundColor,
      border: of.borderTopWidth === '0px' ? 'none' : `${of.borderTopWidth} ${of.borderTopColor}`,
      radius: of.borderTopLeftRadius,
      ...(element.matches('button, select, input') && { height: Math.round(element.getBoundingClientRect().height) }),
      ...(named && { label: [named.fontSize, named.fontWeight, named.color].join(' ') }),
    };
  });
}

/** The colours of the lines at the sides of the element of locator, each with its side. */
export async function linesOf(locator: Locator): Promise<string[]> {
  await settled(locator.page());
  return locator.evaluate((element) => {
    const of = getComputedStyle(element);
    return ['top', 'right', 'bottom', 'left']
      .filter((side) => of.getPropertyValue(`border-${side}-width`) !== '0px')
      .map((side) => `${side} ${of.getPropertyValue(`border-${side}-color`)}`);
  });
}

/** The colour and the size of a checkbox. The browser draws the rest of it itself. */
export const checkboxLookOf = (locator: Locator) =>
  locator.evaluate((element) => {
    const { accentColor, width, height } = getComputedStyle(element);
    return { accentColor, width, height };
  });

export type Look = Awaited<ReturnType<typeof lookOf>>;

/**
 * What page shows in a colour that the theme does not have, or in a font that Omnigrex does not have: each text, surface,
 * and line, and the outline of what has the focus. The theme has its colours as variables whose names begin with
 * `--color-` (redesign plan, section 3.1).
 */
export async function strangersOn(page: Page): Promise<string[]> {
  await settled(page);
  return page.evaluate(() => {
    const names = new Set<string>();
    const collect = (rules: CSSRuleList) => {
      for (const rule of rules) {
        if (rule instanceof CSSStyleRule) {
          for (const property of rule.style) {
            if (property.startsWith('--color-')) {
              names.add(property);
            }
          }
        }
        if ('cssRules' in rule) {
          collect(rule.cssRules as CSSRuleList);
        }
      }
    };
    for (const { cssRules } of document.styleSheets) {
      collect(cssRules);
    }
    const probe = document.body.appendChild(document.createElement('i'));
    const theme = new Set<string>();
    for (const name of names) {
      probe.style.color = '';
      probe.style.color = `var(${name})`;
      theme.add(getComputedStyle(probe).color);
    }
    probe.remove();
    if (theme.size < 10) {
      throw new Error(`the theme has only the colours ${[...theme].join()}`);
    }
    const strangers = new Set<string>();
    for (const element of document.querySelectorAll('body, body *')) {
      if (!element.checkVisibility({ visibilityProperty: true }) || element.closest('svg, option')) {
        continue;
      }
      const of = getComputedStyle(element);
      const text = [...element.childNodes].some((node) => node.nodeType === Node.TEXT_NODE && node.textContent?.trim());
      const writes = text || element.matches('input:not([type=checkbox], [type=radio]), select, textarea');
      const name = `${element.tagName.toLowerCase()} "${element.textContent?.trim().slice(0, 30)}"`;
      const uses: [string, string][] = [['its surface', of.backgroundColor]];
      if (writes) {
        uses.push(['its text', of.color]);
        const code = element.closest('code, pre');
        if (code ? !/mono/i.test(of.fontFamily) : !/^["']?Inter\b/.test(of.fontFamily)) {
          strangers.add(`${name}: the font ${of.fontFamily}`);
        }
      }
      for (const side of ['Top', 'Right', 'Bottom', 'Left'] as const) {
        if (of[`border${side}Width`] !== '0px') {
          uses.push(['its border', of[`border${side}Color`]]);
        }
      }
      if (element === document.activeElement && of.outlineStyle !== 'none') {
        uses.push(['its outline', of.outlineColor]);
      }
      for (const [what, colour] of uses) {
        // A translucent one is a colour of the theme mixed with nothing, which the browser writes in another way.
        if (/^rgb\(/.test(colour) && !theme.has(colour)) {
          strangers.add(`${name}: ${colour} for ${what}`);
        }
      }
    }
    return [...strangers];
  });
}

/** The texts of page with a contrast below 4.5 to 1. */
export async function faintOn(page: Page) {
  await settled(page);
  const { texts, light } = await contrasts(page, 'body *');
  return { faint: texts.filter(({ contrast }) => contrast < 4.5), texts: texts.map(({ text }) => text), light };
}

/**
 * The controls in the contents of page that a finger can miss, because they are lower than 44 pixels. The label of a
 * checkbox or a radio button belongs to it. `within` names the links in texts of people and agents, whose lines stay close.
 */
export const lowOn = (page: Page, within: string[] = []) =>
  page.getByRole('main').evaluate(
    (main, within) =>
      [...main.querySelectorAll('a[href], button, summary, select, input, textarea')]
        .filter((control) => control.checkVisibility({ visibilityProperty: true }))
        // Such as the box of a task in a text.
        .filter((control) => !control.matches('[type=checkbox]:disabled'))
        .filter((control) => !within.includes(control.textContent?.trim() ?? ''))
        .map((control) => {
          const label = control.matches('[type=checkbox], [type=radio]') && (control as HTMLInputElement).labels?.[0];
          const hit = label || control;
          return {
            name: hit.textContent?.trim().slice(0, 40) || control.tagName,
            height: Math.round(hit.getBoundingClientRect().height),
          };
        })
        .filter(({ height }) => height < 44),
    within,
  );

/** The levels of the headings in the contents of page, in their order. */
export const levelsOn = (page: Page) =>
  page
    .getByRole('main')
    .getByRole('heading')
    .evaluateAll((all) => all.map((heading) => Number(heading.tagName.slice(1))));
