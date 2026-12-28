import { answer, expect, type Schemas, test } from './api';

// What a completed Work Item waits for (M9 slice U8).

const banner: Schemas['WorkItem'] = {
  reference: 'W-6',
  title: 'Add a banner',
  repository: 'acme/widgets',
  state: 'completed',
  change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
};
const page6 = (after_merge?: Schemas['WorkItemPage']['after_merge']): Schemas['WorkItemPage'] => ({
  work_item: banner,
  timeline: [],
  plan_revisions: [],
  after_merge,
});

test('a completed Work Item says that a person merges its Change Proposal, and what follows', async ({ page }) => {
  const line = page.getByText('The Workflow ended with its result.');
  const merge = page.getByRole('region', { name: 'Merge Pull Request #7' });
  for (const [after, then] of [
    ['closes', 'Omnigrex then closes the Work Item.'],
    ['stays_open', 'The Work Item then stays open.'],
  ] as const) {
    await answer(page, { pages: [page6(after)] });
    await page.goto('/work-items/W-6');
    await expect(merge).toContainText(`A person merges Pull Request #7 on the Code Host. ${then}`);
    await expect(merge.getByRole('link')).toHaveAttribute('href', 'https://code.example/acme/widgets/pull/7');
    await expect(line).toHaveText('The Workflow ended with its result.');
  }
  await answer(page, { pages: [page6()] });
  await page.goto('/work-items/W-6');
  await expect(line).toHaveText('The Workflow ended with its result.');
  await expect(merge).toHaveCount(0);
});

test('after the merge no page promises that an agent starts, goes on, or reads anything', async ({ page }) => {
  const promise = /next work starts|next runs|starts the next Stage|waits for an answer|waits now|Answer R1/;
  const at = '2026-12-24T10:00:00Z';
  const page7 = (state: Schemas['WorkItem']['state'], merged: boolean): Schemas['WorkItemPage'] => ({
    ...page6(),
    work_item: { ...banner, state, merged },
    timeline: [
      {
        kind: 'question_round',
        at,
        author: { kind: 'agent', name: 'developer' },
        reference: 'R1',
        open: !merged,
        questions: [{ id: 'q1', text: 'Which colour?' }],
      },
      { kind: 'steering', at, author: { kind: 'user', name: 'Ann Nowak' }, reference: 'A1', text: 'Make it red.' },
    ],
  });
  const main = page.getByRole('main');
  for (const state of ['idle', 'waiting_for_input', 'running', 'human_handoff', 'completed', 'dormant'] as const) {
    await answer(page, { pages: [page7(state, false)] });
    await page.goto('/work-items/W-6');
    await expect(main).toContainText(promise);
    await expect(page.getByRole('button', { name: 'Send answers' })).toBeVisible();
    await answer(page, { pages: [page7(state, true)] });
    await page.goto('/work-items/W-6');
    await expect(main).toContainText('The Change Proposal was merged, so no agent starts work on it again.');
    await expect(main).toContainText('When nothing is left to do, close this Work Item.');
    await expect(main).not.toContainText('Waiting for input');
    await expect(main).toContainText('No agent reads a comment any more.');
    await expect(main).not.toContainText(promise);
    await expect(page.getByRole('button', { name: 'Send answers' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Amend A1' }).click();
    await expect(main.getByText('so no agent reads this any more')).toHaveCount(1);
    await expect(main).not.toContainText(promise);
  }
});

test('Home says what a completed Work Item waits for', async ({ page }) => {
  await answer(page, { inbox: [banner, { ...banner, reference: 'W-7', state: 'idle' as const }].map(waits) });
  await page.goto('/');
  const merges = page.getByText('A person now merges Pull Request #7.');
  await expect(page.getByRole('listitem').filter({ hasText: 'W-6' }).filter({ has: merges })).toBeVisible();
  await expect(merges).toHaveCount(1);
});

test('after the merge Home asks no question, and tells to close the Work Item', async ({ page }) => {
  const at = '2026-12-24T10:00:00Z';
  const asks = (merged: boolean): Schemas['InboxEntry'] => ({
    work_item: { ...banner, state: 'waiting_for_input', merged },
    needed: [
      {
        kind: 'question_round',
        at,
        reference: 'R1',
        open: !merged,
        questions: [{ id: 'q1', text: 'Which colour?' }],
      },
    ],
  });
  const [main, link] = [page.getByRole('main'), page.getByRole('link', { name: 'Add a banner' })];
  await answer(page, { inbox: [asks(false)] });
  await page.goto('/');
  await expect(main).toContainText('Which colour?');
  await expect(link).toHaveAttribute('href', '/work-items/W-6#actions');
  await answer(page, { inbox: [asks(true)] });
  await page.goto('/');
  await expect(main).toContainText('When nothing is left to do, close this Work Item.');
  await expect(main).not.toContainText(/Which colour|Waiting for input/);
  await expect(link).toHaveAttribute('href', '/work-items/W-6');
});

const waits = (work_item: Schemas['WorkItem']): Schemas['InboxEntry'] => ({ work_item, needed: [] });
