import { answer, expect, type Schemas, test } from './api';

const at = '2026-12-20T09:00:00Z';
const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const planner: Schemas['Author'] = { kind: 'agent', name: 'planner' };

const greeting: Schemas['WorkItemPage'] = {
  work_item: {
    reference: 'W-1',
    title: 'Greet them',
    repository: 'acme/widgets',
    workflow: 'delivery',
    state: 'running',
    active_stage: 'develop',
    started_at: new Date(Date.now() - 3 * 60 * 60 * 1000).toISOString(),
  },
  timeline: [
    { kind: 'attempt_started', at, attempt: 1 },
    {
      kind: 'question_round',
      at,
      author: planner,
      reference: 'R1',
      questions: [
        {
          id: 'q',
          text: 'Which **tone** has the `greeting`? ![A sketch](https://images.example/sketch.png)',
          options: [
            { id: 'warm', label: 'Warm' },
            { id: 'brief', label: 'Brief' },
          ],
          recommended: 'brief',
        },
      ],
    },
    {
      kind: 'answer',
      at,
      author: ann,
      reference: 'A1',
      target: 'R1',
      answers: [{ question: 'q', option: 'warm' }],
    },
    { kind: 'amendment', at, author: ann, reference: 'A2', target: 'A1', text: 'Not too warm.' },
    { kind: 'steering', at, author: ann, reference: 'A3', text: 'Hurry.' },
    { kind: 'message', at, author: { kind: 'code_host_user', name: 'bob' }, text: 'Fine.' },
    { kind: 'message', at, author: { kind: 'bot', name: 'linter' }, text: 'Clean.' },
    {
      kind: 'review',
      at,
      author: ann,
      review: { verdict: 'approved', commit: '0b5e7c1d2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c' },
    },
  ],
  plan_revisions: [],
};

test('the header and the side column tell where the Work Item stands', async ({ page }) => {
  await answer(page, { pages: [greeting] });
  await page.goto('/work-items/W-1');

  await expect(page.getByText('The Stage develop runs or is queued. Nothing needs you now.')).toBeVisible();
  for (const [name, value] of [
    ['Workflow', 'delivery'],
    ['Started', '3 h ago'],
  ] as const) {
    const fact = page.locator('dl > div').filter({ has: page.getByRole('term').getByText(name, { exact: true }) });
    await expect(fact.getByRole('definition')).toContainText(value);
  }
  await expect(page.getByText('There is no description.')).toBeVisible();
});

test('an entry tells who said it, when, and to what', async ({ page }) => {
  await answer(page, { pages: [greeting] });
  await page.goto('/work-items/W-1');

  const attempt = page.getByRole('heading', { name: /^Attempt 1, started/ });
  await expect(attempt.locator(`time[datetime="${at}"]`)).toContainText('2026');
  const entries = page.getByRole('article');
  for (const [index, words] of [
    'planner agent asked R1',
    'Ann Nowak answered R1 with A1',
    'Ann Nowak amended A1 with A2',
    'Ann Nowak gave the instruction A3',
    'bob on the Code Host',
    'linter bot',
    'Ann Nowak reviewed: Approved',
  ].entries()) {
    await expect(entries.nth(index).getByRole('paragraph').first()).toHaveText(words);
    await expect(entries.nth(index).locator(`time[datetime="${at}"]`)).toContainText('2026');
  }
  await expect(entries.last()).toContainText('Commit 0b5e7c1d2f3a');
});

test('the recommended option is marked, and an answer repeats its question as plain words', async ({ page }) => {
  await answer(page, { pages: [greeting] });
  await page.goto('/work-items/W-1');

  const entries = page.getByRole('article');
  const options = entries.nth(0).getByRole('listitem').getByRole('listitem');
  await expect(options).toHaveText(['Warm', 'Brief (recommended)']);
  await expect(entries.nth(1).getByRole('listitem').getByRole('paragraph')).toHaveText([
    'Which tone has the greeting? A sketch',
    'Warm',
  ]);
});

test('a timeline without entries says so', async ({ page }) => {
  await answer(page, { pages: [{ ...greeting, timeline: [] }] });
  await page.goto('/work-items/W-1');
  await expect(page.getByText('Nothing happened yet.')).toBeVisible();
});
