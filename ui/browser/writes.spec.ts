import { answer, answerWrites, expect, type Schemas, test } from './api';

// What the acceptance scenarios of actions.spec.ts leave open: what a person wrote and the key of a submission outlive
// what goes wrong, and one click is one write.

const page1 = (state: Schemas['WorkItemState']): Schemas['WorkItemPage'] => ({
  work_item: { reference: 'W-1', title: 'Greet them', repository: 'acme/widgets', state },
  timeline: [],
  plan_revisions: [],
});
const accepted: Schemas['ActionResult'] = { accepted: true, by: { kind: 'user', name: 'Ann Nowak' } };
const polish: Schemas['Action'] = {
  kind: 'declared',
  name: 'polish',
  input: 'optional',
  admissible: true,
  key: 'polish-1',
};
const close: Schemas['Action'] = { kind: 'close', admissible: true, key: 'close:0' };
const reopen: Schemas['Action'] = { kind: 'reopen', admissible: true, key: 'reopen:1' };

test('a double click sends one write', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  let sent = 0;
  await page.route('**/actions/polish', async (route) => {
    sent++;
    await new Promise((resolve) => setTimeout(resolve, 300));
    await route.fulfill({ json: accepted });
  });
  await page.goto('/work-items/W-1');
  await page.getByRole('button', { name: 'polish' }).dblclick();
  await expect(page.getByText('Sending…')).toBeVisible();
  await expect(page.getByText('Sending…')).toHaveCount(0);
  expect(sent).toBe(1);
});

test('a refused action keeps what the person wrote, also when it is not possible any more', async ({ page }) => {
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  await answerWrites(page, { accepted: false, reason: 'the work is completed.' });
  await page.goto('/work-items/W-1');
  await page.getByRole('textbox', { name: /polish/ }).fill('Mention the licence.');
  const over = { ...polish, admissible: false, reason: 'no more.', key: 'polish-2' };
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': { actions: [over] } } });
  await page.getByRole('button', { name: 'polish' }).click();
  await expect(page.getByText('no more.')).toBeVisible();
  await expect(page.getByRole('alert')).toContainText('the work is completed.');
  await expect(page.getByRole('textbox', { name: /polish/ })).toHaveValue('Mention the licence.');
});

test('closing says what it does to active work', async ({ page }) => {
  const cancels = page.getByText('Closing cancels the active Attempt');
  await answer(page, { pages: [page1('running')], actions: { 'W-1': { actions: [close] } } });
  await page.goto('/work-items/W-1');
  await expect(cancels).toBeVisible();
  await answer(page, { pages: [page1('completed')], actions: { 'W-1': { actions: [close] } } });
  await page.reload();
  await expect(page.getByRole('button', { name: 'Close' })).toBeEnabled();
  await expect(cancels).toHaveCount(0);
});

test('a Review keeps its key until it is accepted, and other content has another', async ({ page }) => {
  const list = { actions: [reopen], review_commit: 'a'.repeat(40) };
  await answer(page, { pages: [page1('closed')], actions: { 'W-1': list } });
  const writes = await answerWrites(page, 'Away.', 'Away.', accepted, accepted);
  await page.goto('/work-items/W-1');
  const form = page.getByRole('form', { name: 'Give a Review' });
  const give = async (text: string, count: number) => {
    await form.getByRole('radio', { name: 'Only comment' }).check();
    await form.getByRole('textbox', { name: 'Text' }).fill(text);
    await form.getByRole('button', { name: 'Submit the Review' }).click();
    await expect.poll(() => writes.length).toBe(count);
  };
  await give('First.', 1);
  await expect(page.getByRole('alert')).toContainText('Away.');
  await give('Second.', 2);
  await expect(page.getByRole('alert')).toContainText('Away.');
  await give('Second.', 3);
  await expect(form.getByRole('textbox', { name: 'Text' })).toHaveValue('');
  await give('Second.', 4);
  const [first, second, repeated, next] = writes.map(({ key }) => key);
  expect(repeated).toBe(second);
  expect(new Set([first, second, next]).size).toBe(3);
});

test('a Review that a person writes outlives another write', async ({ page }) => {
  const [before, after] = ['a'.repeat(40), 'b'.repeat(40)];
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish], review_commit: before } } });
  await answerWrites(page, accepted, accepted, accepted);
  await page.goto('/work-items/W-1');
  const form = page.getByRole('form', { name: 'Give a Review' });
  const text = form.getByRole('textbox', { name: 'Text' });
  await text.fill('Greet them by name.');

  // The Change Proposal moved meanwhile, which the form says.
  await answer(page, { pages: [page1('running')], actions: { 'W-1': { actions: [polish], review_commit: after } } });
  await page.getByRole('button', { name: 'polish' }).click();
  await expect(form).toContainText('bbbbbbbbbbbb, which is newer than aaaaaaaaaaaa');
  await expect(text).toHaveValue('Greet them by name.');

  // Then the Code Host is away, and nobody knows what is possible.
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { unreachable: 'Away.' } } });
  await page.getByRole('button', { name: 'polish' }).click();
  await expect(page.getByRole('alert')).toContainText('Away.');
  await expect(text).toHaveValue('Greet them by name.');

  // Then it is back, without the Change Proposal.
  await answer(page, { pages: [page1('idle')], actions: { 'W-1': { actions: [polish] } } });
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(form).toContainText('There is no Change Proposal now');
  await expect(text).toHaveValue('Greet them by name.');
});
