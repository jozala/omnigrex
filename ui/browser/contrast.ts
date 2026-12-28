import type { Page } from '@playwright/test';

/**
 * The contrast of each text that page shows in the elements of selector with what is behind it, as WCAG defines it, the
 * luminance of what is behind it, whether the page is light, and the luminance of the page itself.
 */
export const contrasts = (page: Page, selector: string) =>
  page.evaluate((selector) => {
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
      return {
        contrast: (Math.max(text, behind) + 0.05) / (Math.min(text, behind) + 0.05),
        behind,
        light: behind > text,
      };
    };
    const texts = [...document.querySelectorAll(selector)]
      .filter((element) => element.checkVisibility())
      .map((element) => ({
        element,
        text: [...element.childNodes]
          .filter((node) => node.nodeType === Node.TEXT_NODE)
          .map((node) => node.textContent?.trim())
          .join(''),
      }))
      .filter(({ text }) => text !== '')
      .map(({ element, text }) => {
        const { contrast, behind } = measure(element);
        return { text, contrast, behind };
      });
    const { light, behind } = measure(document.body);
    return { texts, light, behind };
  }, selector);
