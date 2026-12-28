import type { Page } from '@playwright/test';
import { expect } from './api';

/** The size of a phone, on which the navigation is behind a button. */
export const phone = { width: 390, height: 844 };

/** The navigation of Omnigrex, while it is shown. A page may have one of its own, such as the way back to a list. */
export const navigation = (page: Page) =>
  page.getByRole('navigation').filter({ has: page.getByRole('link', { name: 'Usage' }) });

/** The text that a person sees. The navigation of the other width may be in the document, too, but hidden. */
export const seen = (page: Page, text: string) => page.getByText(text, { exact: true }).filter({ visible: true });

/** The button that opens the navigation on a phone. */
export const menuButton = (page: Page) => page.getByRole('button', { name: /menu|navigation/i });

/** Opens the navigation as a person on a phone does. */
export async function openMenu(page: Page): Promise<void> {
  await expect(menuButton(page)).toBeVisible();
  await menuButton(page).click();
  await expect(navigation(page).getByRole('link', { name: 'Home' })).toBeVisible();
}

/**
 * Checks that Home says that count Work Items wait, or no number when none does. That is what a screen reader finds in the
 * navigation from Home up to the next page there, which is the inbox.
 */
export async function expectWaiting(page: Page, count: number, options?: { timeout: number }): Promise<void> {
  await expect(navigation(page).getByRole('link', { name: 'Home' })).toBeVisible();
  // A number alone does not tell what it counts to somebody who hears it.
  const words = new RegExp(`\\b${count}\\b.*(wait|need)|(wait|need).*\\b${count}\\b`, 'i');
  await expect
    .poll(
      async () => (await navigation(page).ariaSnapshot()).match(/link "Home.*?(?=link "Inbox)/s)?.[0] ?? '',
      options,
    )
    .toMatch(count === 0 ? /^link "Home\D*$/ : words);
}
