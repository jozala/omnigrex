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
  for (const [after, then] of [
    ['closes', 'Omnigrex then closes the Work Item.'],
    ['stays_open', 'The Work Item then stays open.'],
  ] as const) {
    await answer(page, { pages: [page6(after)] });
    await page.goto('/work-items/W-6');
    await expect(line).toContainText(`A person now merges Pull Request #7 on the Code Host. ${then}`);
    await expect(line.getByRole('link')).toHaveAttribute('href', 'https://code.example/acme/widgets/pull/7');
  }
  await answer(page, { pages: [page6()] });
  await page.goto('/work-items/W-6');
  await expect(line).toHaveText('The Workflow ended with its result.');
});

test('after the merge no page promises that an agent starts, goes on, or reads anything', async ({ page }) => {
  const promise = /next work starts|next runs|starts the next Stage|waits for an answer|waits now|Answer R1/;
  const at = '2026-12-24T10:00:00Z';
  const page7 = (state: Schemas['WorkItem']['state'], merged: boolean): Schemas['WorkItemPage'] => ({
    ...page6(),
    work_item: { ...banner, state },
    merged,
    timeline: [
      {
        kind: 'question_round',
        at,
        author: { kind: 'agent', name: 'developer' },
        reference: 'R1',
        open: true,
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
    await expect(main).toContainText('so no agent reads a comment any more');
    await expect(main).not.toContainText(promise);
    await expect(page.getByRole('button', { name: 'Send answers' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Amend A1' }).click();
    await expect(main).toContainText('only an agent that works now reads this');
    await expect(main).not.toContainText(promise);
  }
});

test('the inbox says what a completed Work Item waits for', async ({ page }) => {
  await answer(page, { inbox: [banner, { ...banner, reference: 'W-7', state: 'idle' as const }].map(waits) });
  await page.goto('/inbox');
  const merges = page.getByText('A person now merges the Change Proposal on the Code Host.');
  await expect(page.getByRole('listitem').filter({ hasText: 'W-6' }).filter({ has: merges })).toBeVisible();
  await expect(merges).toHaveCount(1);
});

const waits = (work_item: Schemas['WorkItem']): Schemas['InboxEntry'] => ({ work_item, needed: [] });
