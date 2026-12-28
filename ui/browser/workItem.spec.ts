import type { Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';

// M9 slice U2, the page of a Work Item (UI-Q5, Q6, Q7, Q9, Q17, Q23; M9 plan sections 2.4 and 4.1).
// The scenarios of internal/scenario/configurabletarget cover what the API answers.
// Each entry of the timeline is an article, and each plan revision an item of the region "Plan revisions".

const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'waiting_for_input',
  active_stage: 'review',
  change_proposal: { name: 'Pull Request #7', url: 'https://code.example/acme/widgets/pull/7' },
  ci_outcome: 'passed',
  started_at: '2026-12-20T09:00:00Z',
};

const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };
const reviewer: Schemas['Author'] = { kind: 'agent', name: 'reviewer' };
const omnigrex: Schemas['Author'] = { kind: 'omnigrex', name: 'Omnigrex' };
const onTheCodeHost = (name: string): Schemas['Author'] => ({ kind: 'code_host_user', name });

const minute = (minutes: number) => new Date(Date.UTC(2026, 11, 20, 9, minutes)).toISOString();

/**
 * Every kind of entry, each with what a person has to see of it. The start of an Attempt is a heading, and what a run of a
 * Stage has after its start is in the row of the run.
 */
const told: { entry: Schemas['TimelineEntry']; seen: (string | RegExp)[]; in?: 'heading' | 'run' }[] = [
  {
    entry: { kind: 'human_action', at: minute(0), author: ann, text: 'Started the Workflow delivery.' },
    seen: ['Ann Nowak', 'Started the Workflow delivery.'],
  },
  { entry: { kind: 'attempt_started', at: minute(0), attempt: 1 }, seen: [/attempt 1/i, /started/i], in: 'heading' },
  { entry: { kind: 'stage_started', at: minute(0), stage: 'develop' }, seen: ['develop', 'published', '6 min'] },
  {
    entry: { kind: 'message', at: minute(1), author: developer, text: 'I will write the *farewell*.' },
    seen: ['developer', 'I will write the farewell.'],
  },
  {
    entry: {
      kind: 'question_round',
      at: minute(2),
      author: developer,
      reference: 'R1',
      text: 'Two things are open.',
      questions: [
        {
          id: 'q-language',
          text: 'Which language?',
          options: [
            { id: 'pl', label: 'In Polish' },
            { id: 'en', label: 'In English' },
          ],
          recommended: 'en',
        },
        { id: 'q-file', text: 'Which file?' },
      ],
    },
    seen: [
      'developer',
      'Two things are open.',
      'Which language?',
      'In Polish',
      'In English',
      /recommended/i,
      'Which file?',
    ],
  },
  {
    entry: {
      kind: 'answer',
      at: minute(3),
      author: ann,
      reference: 'A1',
      target: 'R1',
      answers: [
        { question: 'q-language', option: 'pl', text: 'With all diacritics.' },
        { question: 'q-file', text: 'farewell.txt' },
      ],
    },
    seen: ['Ann Nowak', 'In Polish', 'With all diacritics.', 'farewell.txt'],
  },
  {
    entry: { kind: 'steering', at: minute(4), author: ann, reference: 'A2', text: 'Leave the greeting alone.' },
    seen: ['Ann Nowak', 'Leave the greeting alone.'],
  },
  {
    entry: { kind: 'amendment', at: minute(5), author: ann, reference: 'A3', target: 'A1', text: 'Not in Polish.' },
    seen: ['Ann Nowak', 'Not in Polish.'],
  },
  {
    entry: {
      kind: 'outcome',
      at: minute(6),
      author: developer,
      stage: 'develop',
      outcome: 'published',
      text: 'Wrote the farewell.',
    },
    seen: ['developer', 'published', 'Wrote the farewell.'],
    in: 'run',
  },
  {
    entry: {
      kind: 'stage_output',
      at: minute(6),
      author: developer,
      stage: 'develop',
      outcome: 'published',
      text: 'The farewell has *one* line.',
    },
    seen: ['developer', 'The farewell has one line.'],
    in: 'run',
  },
  { entry: { kind: 'stage_ended', at: minute(6), stage: 'develop' }, seen: ['develop', '6 min'], in: 'run' },
  {
    entry: { kind: 'stage_dropped', at: minute(6), stage: 'respond' },
    seen: ['respond', /did not start, because .* new commit/],
  },
  {
    entry: { kind: 'stage_not_started', at: minute(6), stage: 'respond' },
    seen: ['respond', /did not start, because the work ended or stopped/],
  },
  {
    entry: {
      kind: 'message',
      at: minute(7),
      author: onTheCodeHost('bob'),
      text: 'Name it farewell.txt.',
      url: 'https://code.example/acme/widgets/issues/5#comment-1',
      edited: true,
    },
    seen: ['bob', 'Name it farewell.txt.', /edited/i],
  },
  {
    entry: {
      kind: 'message',
      at: minute(8),
      author: onTheCodeHost('alice'),
      url: 'https://code.example/acme/widgets/issues/5#comment-2',
      deleted: true,
    },
    seen: ['alice', /deleted/i],
  },
  {
    entry: {
      kind: 'review',
      at: minute(9),
      author: reviewer,
      text: 'The farewell is too long.',
      review: {
        verdict: 'changes_requested',
        commit: '0b5e7c1d2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c',
        comments: [
          { path: 'docs/farewell.md', start_line: 12, line: 17, side: 'after', text: 'Say this in one sentence.' },
        ],
      },
    },
    seen: [
      'reviewer',
      'The farewell is too long.',
      /changes requested/i,
      'docs/farewell.md',
      /12\D{1,12}17/,
      'Say this in one sentence.',
    ],
  },
  {
    entry: {
      kind: 'human_handoff',
      at: minute(10),
      author: omnigrex,
      attempt: 1,
      cause: 'The agent needs a human decision.',
      text: 'The licence is open.',
    },
    seen: [/human handoff/i, 'The agent needs a human decision.', 'The licence is open.'],
  },
  {
    entry: { kind: 'refusal', at: minute(11), author: omnigrex, text: 'Omnigrex did not start a new Attempt.' },
    seen: ['Omnigrex did not start a new Attempt.'],
  },
  { entry: { kind: 'attempt_completed', at: minute(12), attempt: 2 }, seen: [/attempt 2/i, /completed/i] },
  { entry: { kind: 'attempt_cancelled', at: minute(13), attempt: 3 }, seen: [/attempt 3/i, /cancelled/i] },
  {
    entry: {
      kind: 'stage_output',
      at: minute(14),
      author: { kind: 'agent', name: 'planner' },
      stage: 'planning',
      outcome: 'planned',
      plan_revision: 'P1',
    },
    seen: ['planner', 'P1'],
  },
];

const pageOf = (workItem: Schemas['WorkItem'], rest: Partial<Schemas['WorkItemPage']>): Schemas['WorkItemPage'] => ({
  work_item: workItem,
  timeline: [],
  plan_revisions: [],
  ...rest,
});

test('Home leads to the page of a Work Item', async ({ page }) => {
  await answer(page, { workItems: [farewell], pages: [pageOf(farewell, { description: 'Say goodbye.' })] });
  await page.goto('/');

  const link = page.getByRole('row', { name: 'W-3' }).getByRole('link', { name: 'Add a farewell' });
  await expect(link).toHaveAttribute('href', '/work-items/W-3');
  await link.click();
  await expect(page).toHaveURL('/work-items/W-3');
  await expect(page.getByRole('heading', { name: 'Add a farewell' })).toBeVisible();
  await expect(page.getByText('Say goodbye.')).toBeVisible();
});

for (const { outcome, name } of [
  { outcome: 'passed', name: 'Passed' },
  { outcome: 'failed', name: 'Failed' },
  { outcome: 'timed_out', name: 'Timed out' },
] as const) {
  test(`a last CI that ${name.toLowerCase()} has its name`, async ({ page }) => {
    await answer(page, { pages: [pageOf({ ...farewell, ci_outcome: outcome }, {})] });
    await page.goto('/work-items/W-3');
    await expect(page.getByRole('definition').filter({ hasText: new RegExp(`^${name}$`) })).toBeVisible();
  });
}

test('timeline-merges-conversation-and-state', async ({ page }) => {
  const timeline = told.map(({ entry }) => entry);
  const description = 'Say goodbye to contributors.\n\n- in Polish';
  await answer(page, { pages: [pageOf(farewell, { description, timeline })] });
  await page.goto('/work-items/W-3');

  await expect(page.getByRole('heading', { name: 'Add a farewell' })).toBeVisible();
  const main = page.getByRole('main');
  for (const text of ['W-3', 'acme/widgets', 'Question answered', 'Passed', 'Say goodbye to contributors.']) {
    await expect(main).toContainText(text);
  }
  await page.getByRole('region', { name: 'Description' }).locator('summary').click();
  await expect(page.getByRole('listitem').filter({ hasText: /^in Polish$/ })).toBeVisible();
  await expect(main.getByRole('link', { name: 'Pull Request #7' })).toHaveAttribute(
    'href',
    'https://code.example/acme/widgets/pull/7',
  );

  const entries = page.getByRole('article');
  await expect(entries).toHaveCount(told.filter((one) => !one.in).length);
  const run = entries.filter({ hasText: 'develop' }).filter({ hasText: '6 min' });
  await run.locator('summary').click();
  const heading = page.getByRole('heading', { name: 'Attempt 1' });
  let row = -1;
  for (const { entry, seen, in: place } of told) {
    row += place ? 0 : 1;
    const shown = place ? { heading, run }[place] : entries.nth(row);
    for (const text of seen) {
      await expect(shown, `the entry ${entry.kind} at ${entry.at}`).toContainText(text);
    }
    const original = shown.locator(`a[href="${entry.url}"]`);
    await expect(original, `the link to the original of the entry at ${entry.at}`).toHaveCount(entry.url ? 1 : 0);
  }
  await expect(entries.filter({ hasText: /edited/i })).toHaveCount(1);
  await expect(entries.filter({ hasText: /deleted/i })).toHaveCount(1);
});

test('a Human Handoff leaves out a report of which Omnigrex cut the end', async ({ page }) => {
  const report = `The licence is open. ${'It needs a person. '.repeat(210)}`.trim();
  const cut = `Stage develop declared blocked: ${report}`.slice(0, 3997);
  const at = minute(6);
  await answer(page, {
    pages: [
      pageOf(farewell, {
        timeline: [
          { kind: 'stage_started', at: minute(0), stage: 'develop' },
          { kind: 'outcome', at, author: developer, stage: 'develop', outcome: 'blocked', text: report },
          { kind: 'stage_ended', at, stage: 'develop' },
          { kind: 'human_handoff', at, author: omnigrex, attempt: 1, cause: 'It is blocked.', text: `${cut}...` },
        ],
      }),
    ],
  });
  await page.goto('/work-items/W-3');
  const handoff = page.getByRole('article').filter({ hasText: 'Human Handoff' });
  await expect(handoff).toContainText('It is blocked.');
  await expect(handoff).not.toContainText('The licence is open.');
});

test('a Work Item that nobody started has a page', async ({ page }) => {
  const logo: Schemas['WorkItem'] = {
    reference: 'W-1',
    title: 'Add a logo',
    repository: 'acme/widgets',
    state: 'not_started',
  };
  await answer(page, { pages: [pageOf(logo, {})] });
  await page.goto('/work-items/W-1');

  await expect(page.getByRole('heading', { name: 'Add a logo' })).toBeVisible();
  await expect(page.getByRole('main')).toContainText('Not started');
  await expect(page.getByRole('article')).toHaveCount(0);
});

test('a Work Item that does not exist is not found', async ({ page }) => {
  await answer(page, {});
  await page.goto('/work-items/W-99');

  await expect(page.getByRole('alert')).toContainText('There is no Work Item W-99.');
});

/** What opens the plan revision reference: a link or a button. */
const opens = (page: Page, reference: string) => {
  const name = new RegExp(`\\b${reference}\\b`);
  const revisions = page.getByRole('region', { name: 'Plan revisions' });
  return revisions.getByRole('link', { name }).or(revisions.getByRole('button', { name }));
};

test('plan-revision-readable', async ({ page }) => {
  const plan = (name: string) =>
    [`# The ${name} plan`, ...Array.from({ length: 200 }, (_, line) => `${name} step ${line + 1}.`)].join('\n\n');
  const revisions: Schemas['PlanRevision'][] = [
    { reference: 'P1', written_at: minute(0), published: true },
    { reference: 'P2', written_at: minute(30), published: false },
  ];
  await answer(page, {
    pages: [pageOf(farewell, { plan_revisions: revisions })],
    plans: { P1: plan('first'), P2: plan('second') },
  });
  await page.goto('/work-items/W-3');

  const listed = page.getByRole('region', { name: 'Plan revisions' }).getByRole('listitem');
  await expect(listed).toHaveCount(2);
  const published = /(?<!not )published/i;
  await expect(listed.filter({ hasText: 'P1' })).toContainText(published);
  await expect(listed.filter({ hasText: 'P2' })).not.toContainText(published);

  for (const [reference, name] of [
    ['P1', 'first'],
    ['P2', 'second'],
  ] as const) {
    await page.goto('/work-items/W-3');
    await opens(page, reference).click();
    await expect(page.getByRole('heading', { name: `The ${name} plan` })).toBeVisible();
    await expect(page.getByText(`${name} step 1.`, { exact: true })).toBeVisible();
    await expect(page.getByText(`${name} step 200.`, { exact: true })).toBeVisible();
    for (const role of ['button', 'link'] as const) {
      await expect(page.getByRole(role, { name: /compare|approve/i })).toHaveCount(0);
    }
  }
});

/** Markdown from the place of the page, with everything in it that must not become active content. */
const hostile = (place: string) => `
- item of ${place}

[link of ${place}](https://docs.example/${place})

<script>window.ran = 'a script'</script>

<img src="/missing.png" onerror="window.ran = 'an error handler'">

<svg onload="window.ran = 'a load handler'"></svg>

<iframe srcdoc="<script>parent.ran = 'a frame'</script>"></iframe>

<object data="/missing"></object><embed src="/missing">

<style>main { outline: 1px solid red }</style>

<form action="https://evil.example/"><button>raw button</button></form>

<mark onclick="window.ran = 'a click handler'">raw mark</mark> and <a href="javascript:window.ran = 'a raw link'">raw link</a>

[script link](javascript:window.ran='a-link') [encoded link](java&#115;cript:window.ran='an-encoded-link')
[data link](data:text/html,<script>1</script>) [other link](vbscript:run) <javascript:window.ran='an-autolink'>
[reference link][target]

[target]: JaVaScRiPt:window.ran='a-reference'
`;

/** Checks that the Markdown of each place is rendered and that nothing of its HTML is in the document. */
async function expectInert(page: Page, places: string[]): Promise<void> {
  for (const place of places) {
    const item = page.getByRole('listitem').filter({ hasText: new RegExp(`^\\s*item of ${place}\\s*$`) });
    await expect(item, `the Markdown list of the ${place}`).toBeVisible();
    const link = page.getByRole('link', { name: `link of ${place}`, exact: true });
    await expect(link).toHaveAttribute('href', `https://docs.example/${place}`);
  }
  // The policy of Omnigrex would stop all of this from running, so the document itself must be free of it.
  const active = await page.evaluate(() => {
    const raw = 'main :is(script, iframe, object, embed, style, mark, img[src="/missing.png"], form[action*="evil"])';
    const elements = [...document.querySelectorAll('body *')];
    return [
      ...[...document.querySelectorAll(raw)].map((element) => element.outerHTML),
      ...elements
        .filter((element) => element.getAttributeNames().some((name) => name.startsWith('on')))
        .map((element) => element.outerHTML),
      ...elements
        .filter((element) => element instanceof HTMLAnchorElement && element.hasAttribute('href'))
        .map((element) => (element as HTMLAnchorElement).href)
        .filter((href) => !/^https?:/.test(href)),
    ];
  });
  expect(active, 'the active content in the document').toEqual([]);
  expect(await page.evaluate(() => (window as { ran?: string }).ran)).toBeUndefined();
}

test('raw-html-is-not-rendered', async ({ page }) => {
  const at = minute(0);
  const timeline: Schemas['TimelineEntry'][] = [
    { kind: 'message', at, author: developer, text: hostile('message') },
    { kind: 'steering', at, author: ann, reference: 'A1', text: hostile('steering') },
    { kind: 'amendment', at, author: ann, reference: 'A2', target: 'A1', text: hostile('amendment') },
    {
      kind: 'question_round',
      at,
      author: developer,
      reference: 'R1',
      text: hostile('introduction'),
      questions: [{ id: 'q', text: hostile('question') }],
    },
    {
      kind: 'answer',
      at,
      author: ann,
      reference: 'A3',
      target: 'R1',
      answers: [{ question: 'q', text: hostile('answer') }],
    },
    {
      kind: 'answer',
      at,
      author: onTheCodeHost('bob'),
      reference: 'A4',
      target: 'R1',
      text: hostile('comment'),
      url: 'https://code.example/1',
    },
    { kind: 'outcome', at, author: developer, stage: 'develop', outcome: 'done', text: hostile('summary') },
    { kind: 'stage_output', at, author: developer, stage: 'develop', outcome: 'done', text: hostile('output') },
    {
      kind: 'review',
      at,
      author: reviewer,
      text: hostile('review'),
      review: {
        verdict: 'commented',
        comments: [{ path: 'a.md', start_line: 1, line: 1, side: 'after', text: hostile('inline') }],
      },
    },
    { kind: 'human_handoff', at, author: omnigrex, attempt: 1, cause: 'It is blocked.', text: hostile('detail') },
  ];
  await answer(page, {
    pages: [
      pageOf(farewell, {
        description: hostile('description'),
        timeline,
        plan_revisions: [{ reference: 'P1', written_at: at, published: false }],
      }),
    ],
    plans: { P1: hostile('plan') },
  });

  await page.goto('/work-items/W-3');
  await expect(page.getByRole('article').first()).toBeVisible();
  // Also not where only the beginning of a text is there.
  await expectInert(page, []);
  await page.getByRole('region', { name: 'Description' }).locator('summary').click();
  await page.getByRole('article').locator('summary').click();
  await expectInert(page, [
    'description',
    'message',
    'steering',
    'amendment',
    'introduction',
    'question',
    'answer',
    'comment',
    'summary',
    'output',
    'review',
    'inline',
    'detail',
  ]);
  await opens(page, 'P1').click();
  await expectInert(page, ['plan']);
});
