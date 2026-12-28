import { expect, type Locator, type Page } from '@playwright/test';

// How a person reaches the forms on the page of a Work Item that wait behind a button.

/** Opens the dialog of the Review and returns it. */
export async function openReview(page: Page): Promise<Locator> {
  await page.getByRole('button', { name: 'Give a Review', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Give a Review' });
  await expect(dialog).toBeVisible();
  return dialog;
}

/** Goes back to the page behind the dialog of the Review, which keeps what is written in it. */
export async function leaveReview(page: Page): Promise<void> {
  await page.getByRole('dialog').getByRole('button', { name: 'Back', exact: true }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
}

/** Opens the field for the text of an action, which in the panel has a button of its own. */
export async function openText(page: Page, action: string): Promise<Locator> {
  const [own, note] = [action, `Add a note to ${action}`].map((name) =>
    page.getByRole('button', { name, exact: true }),
  );
  await expect(own as Locator).toBeEnabled();
  await ((await note?.isVisible()) ? note : own)?.click();
  const field = page.getByRole('textbox', { name: `Text for ${action}` });
  await expect(field).toBeFocused();
  return field;
}
