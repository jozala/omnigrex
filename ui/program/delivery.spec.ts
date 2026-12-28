import { devices, expect, type Page, test } from '@playwright/test';

// M9 slice U8, ui-only-delivery-reaches-merge in a browser (UI-Q3, Q9, Q22, Q25, Q36, Q40, Q45): what a person does and
// sees from creating a Work Item to its merge, over Omnigrex itself (TestServesTheUIToABrowser). The scenario of the same
// name in internal/scenario/configurabletarget covers what the API tells at each step. No page is loaded again here to
// see what happened: an open page follows it.

const { defaultBrowserType: _, ...phone } = devices['Pixel 7'];

const state = (page: Page, name: string) => page.getByText(name, { exact: true }).first();
const fitsPhone = async (page: Page) =>
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);

test('ui-only-delivery-reaches-merge', async ({ page: desktop, browser }) => {
  // At a desk Ann creates the Work Item and starts its Workflow.
  await desktop.goto('/');
  await desktop.getByRole('link', { name: 'New Work Item', exact: true }).click();
  await desktop.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await desktop.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await desktop.getByRole('textbox', { name: 'Description' }).fill('Greet new contributors.');
  await desktop.getByRole('combobox', { name: 'Workflow' }).selectOption('development');
  await desktop.getByRole('button', { name: 'Create Work Item' }).click();
  await expect(desktop).toHaveURL('/work-items/W-1');
  await expect(desktop.getByRole('heading', { name: 'Add a greeting', level: 1 })).toBeVisible();
  await expect(state(desktop, 'Waiting for input')).toBeVisible();

  // On her phone Home leads her to the panel with the questions, which she answers.
  const mobile = await (await browser.newContext({ ...phone, baseURL: test.info().project.use.baseURL })).newPage();
  await mobile.goto('/');
  const waiting = mobile.getByRole('listitem').filter({ hasText: 'W-1' });
  await expect(waiting).toContainText('What is the file called?');
  await fitsPhone(mobile);
  await waiting.getByRole('link', { name: 'Add a greeting' }).tap();
  await expect(mobile).toHaveURL('/work-items/W-1#actions');
  await expect(mobile.locator(':target')).toContainText('What is the file called?');
  await expect(mobile.locator(':target')).toBeInViewport();
  await fitsPhone(mobile);
  await mobile
    .getByRole('group', { name: 'Which tongue should the greeting use?' })
    .getByText('Polish with diacritics')
    .tap();
  await mobile
    .getByRole('group', { name: 'What is the file called?' })
    .getByRole('textbox')
    .fill('Call it welcome.txt.');
  await mobile.getByRole('button', { name: 'Send answers' }).tap();
  await mobile.getByRole('dialog').getByRole('button', { name: /send/i }).tap();
  await expect(mobile.getByRole('article').filter({ hasText: 'answered R1' })).toContainText('Call it welcome.txt.');

  // The agent is blocked. She resumes it with a note.
  await expect(state(mobile, 'Human Handoff')).toBeVisible();
  await mobile.goto('/');
  await expect(waiting).toContainText('The licence needs a decision.');
  await fitsPhone(mobile);
  await waiting.getByRole('link', { name: 'Add a greeting' }).tap();
  await mobile.getByRole('textbox', { name: /Note for the agent/ }).fill('CC0 it is.');
  await mobile.getByRole('button', { name: 'Resume' }).tap();
  await expect(mobile.getByRole('article').filter({ hasText: 'CC0 it is.' })).toContainText('Ann Nowak');
  await fitsPhone(mobile);

  // The page at her desk followed all of that, up to the approval of the Change Proposal, which she reviews.
  await expect(state(desktop, 'Completed')).toBeVisible();
  await expect(desktop.getByRole('article').filter({ hasText: 'CC0 it is.' })).toBeVisible();
  await expect(desktop.getByRole('link', { name: /Pull Request #1/ }).first()).toBeVisible();
  await desktop.getByRole('button', { name: 'Give a Review', exact: true }).click();
  const review = desktop.getByRole('dialog', { name: 'Give a Review' });
  await review.getByRole('radio', { name: /approve/i }).check();
  await review.getByRole('textbox', { name: 'Text', exact: true }).fill('Just what I asked for.');
  await review.getByRole('button', { name: 'Submit the Review' }).click();
  await expect(review).toHaveCount(0);
  await expect(desktop.getByRole('article').filter({ hasText: 'Just what I asked for.' })).toBeVisible();

  // Bob merges, which closes the Work Item, and nothing waits for a person any more.
  await expect(state(desktop, 'Closed')).toBeVisible();
  await desktop.getByRole('navigation', { name: 'Omnigrex' }).getByRole('link', { name: 'Home' }).click();
  await expect(desktop.getByText('Nothing needs you now.')).toBeVisible();
});
