import { answer, expect, type Schemas, test } from './api';

// M9 slice U3, the inbox (UI-Q7, Q22, Q45; M9 plan section 2.4).
// The scenarios of internal/scenario/configurabletarget cover what is in it. Each Work Item of it is an item of a list.

const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };
const at = '2026-12-20T09:00:00Z';

const workItem = (reference: string, title: string, state: Schemas['WorkItemState']): Schemas['WorkItem'] => ({
  reference,
  title,
  repository: 'acme/widgets',
  workflow: 'delivery',
  state,
});

const noted = (text: string): Schemas['TimelineEntry'] => ({
  kind: 'outcome',
  at,
  author: developer,
  stage: 'develop',
  outcome: 'noted',
  text,
});

const farewell: Schemas['InboxEntry'] = {
  work_item: workItem('W-3', 'Add a farewell', 'waiting_for_input'),
  needed: [
    {
      kind: 'question_round',
      at,
      author: developer,
      reference: 'R1',
      open: true,
      questions: [{ id: 'q-file', text: 'Which file?' }],
    },
  ],
};

/** An entry for each reason, with what a person has to see of it. */
const waiting: { entry: Schemas['InboxEntry']; seen: string[] }[] = [
  { entry: farewell, seen: ['Add a farewell', 'acme/widgets', 'Waiting for input', 'Which file?'] },
  {
    entry: {
      work_item: workItem('W-4', 'Add a licence', 'human_handoff'),
      needed: [
        {
          kind: 'human_handoff',
          at,
          author: { kind: 'omnigrex', name: 'Omnigrex' },
          attempt: 1,
          cause: 'The agent is blocked and needs a person.',
          text: 'The licence needs a *decision*.',
        },
      ],
    },
    seen: ['Human Handoff', 'The agent is blocked and needs a person.', 'The licence needs a decision.'],
  },
  {
    entry: { work_item: workItem('W-5', 'Look at the names', 'idle'), needed: [noted('The names are fine.')] },
    seen: ['Idle', 'The names are fine.'],
  },
  {
    entry: {
      work_item: {
        ...workItem('W-6', 'Add a banner', 'completed'),
        change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
      },
      needed: [noted('Added the banner.')],
    },
    seen: ['Completed', 'Added the banner.', 'Pull Request #7'],
  },
];

test('inbox-shows-each-reason', async ({ page }) => {
  await answer(page, { inbox: waiting.map(({ entry }) => entry) });
  await page.goto('/');
  const link = page.getByRole('link', { name: 'Inbox' });
  await expect(link).toBeVisible();
  await link.click();
  await expect(page).toHaveURL('/inbox');
  await expect(page).toHaveTitle('Inbox - Omnigrex');
  await expect(page.getByRole('heading', { name: 'Inbox', level: 1 })).toBeVisible();

  for (const { entry, seen } of waiting) {
    const { reference, title, change_proposal: proposal } = entry.work_item;
    const shown = page.getByRole('listitem').filter({ hasText: reference });
    for (const text of seen) {
      await expect(shown, `${reference} in the inbox`).toContainText(text);
    }
    await expect(shown.getByRole('link', { name: title })).toHaveAttribute(
      'href',
      new RegExp(`^/work-items/${reference}(#|$)`),
    );
    if (proposal) {
      await expect(shown.getByRole('link', { name: proposal.name })).toHaveAttribute('href', proposal.url);
    }
  }
});

test('the inbox can show only what involves the person', async ({ page }) => {
  await answer(page, { inbox: waiting.map(({ entry }) => entry), involved: ['W-5'] });
  await page.goto('/inbox');
  const names = page.getByRole('link', { name: 'Look at the names' });
  const licence = page.getByRole('link', { name: 'Add a licence' });
  await expect(licence).toBeVisible();

  const mine = page.getByRole('checkbox', { name: /involving me/i });
  await mine.check();
  await expect(licence).toHaveCount(0);
  await expect(names).toBeVisible();
  await mine.uncheck();
  await expect(licence).toBeVisible();
});

test('an empty inbox says so', async ({ page }) => {
  await answer(page, {});
  await page.goto('/inbox');
  await expect(page.getByRole('heading', { name: 'Inbox', level: 1 })).toBeVisible();
  await expect(page.getByRole('main')).toContainText(/nothing|no work items/i);
});

test('the inbox shows Markdown without its HTML', async ({ page }) => {
  const text =
    'It is **bold**.\n\n<img src="/missing.png" onerror="window.ran = true"> [bad](javascript:window.ran=true)';
  await answer(page, {
    inbox: [{ work_item: workItem('W-5', 'Look at the names', 'idle'), needed: [noted(text)] }],
  });
  await page.goto('/inbox');
  await expect(page.getByText('bold', { exact: true })).toBeVisible();
  await expect(page.locator('main img, main a[href^="javascript"]')).toHaveCount(0);
});
