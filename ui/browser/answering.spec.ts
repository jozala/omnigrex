import type { Locator, Page } from '@playwright/test';
import { answer, decides, expect, type Schemas, test } from './api';

// M9 slice U3, what a person writes on the page of a Work Item (UI-Q9, Q10, Q12, Q39, Q45; M9 plan section 2.4).
// The scenarios of internal/scenario/configurabletarget cover what the writes do. Each question of an open round is a
// group with the name of its text, which holds its options as buttons, of which one can be chosen, and a text field.

const developer: Schemas['Author'] = { kind: 'agent', name: 'developer' };
const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const at = '2026-12-20T09:00:00Z';

const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  workflow: 'delivery',
  state: 'waiting_for_input',
  active_stage: 'develop',
};

const round: Schemas['TimelineEntry'] = {
  kind: 'question_round',
  at,
  author: developer,
  reference: 'R2',
  text: 'Three things are open.',
  open: true,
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
    {
      id: 'q-licence',
      text: 'Which licence?',
      options: [
        { id: 'mit', label: 'MIT terms' },
        { id: 'cc0', label: 'Public domain' },
      ],
    },
  ],
};

/** A round that was replaced takes no answer, so nothing asks for one. */
const replaced: Schemas['TimelineEntry'] = {
  kind: 'question_round',
  at,
  author: developer,
  reference: 'R1',
  questions: [{ id: 'q-old', text: 'Which colour?', options: [{ id: 'blue', label: 'Blue' }] }],
};

const steered: Schemas['TimelineEntry'] = {
  kind: 'steering',
  at,
  author: ann,
  reference: 'A1',
  text: 'Leave the greeting alone.',
};

const accepted: Schemas['ActionResult'] = { accepted: true, by: ann };

const pageWith = (...timeline: Schemas['TimelineEntry'][]) => ({
  pages: [{ work_item: farewell, timeline, plan_revisions: [] }],
});

const question = (page: Page, text: string) => page.getByRole('group', { name: text });
const choices = (group: Locator, name: string | RegExp) =>
  group.getByRole('button', { name }).or(group.getByRole('radio', { name }));
const chosen = (within: Page | Locator) =>
  within.getByRole('button', { pressed: true }).or(within.getByRole('radio', { checked: true }));
const send = (page: Page) => page.getByRole('button', { name: 'Send answers' });
const dialog = (page: Page) => page.getByRole('dialog').or(page.getByRole('alertdialog'));

test('round-answered-with-options', async ({ page }) => {
  await answer(page, pageWith(replaced, round));
  const answers: Schemas['Answer'][] = [
    { question: 'q-language', option: 'pl', text: 'With all diacritics.' },
    { question: 'q-file', text: 'farewell.txt' },
    { question: 'q-licence', option: 'cc0' },
  ];
  const writes = await decides(page, 'W-3/answers', async () => {
    const answered = { ...round, open: undefined };
    const given: Schemas['TimelineEntry'] = { kind: 'answer', at, author: ann, reference: 'A1', target: 'R2', answers };
    await answer(page, pageWith(replaced, answered, given));
    return accepted;
  });
  await page.goto('/work-items/W-3');

  const language = question(page, 'Which language?');
  await expect(choices(language, /./)).toHaveCount(2);
  await expect(choices(language, /recommended/i)).toHaveCount(1);
  await expect(choices(language, /In English.*recommended/i)).toHaveCount(1);
  await expect(chosen(page), 'what is chosen before the person chose').toHaveCount(0);
  await expect(question(page, 'Which colour?')).toHaveCount(0);

  await language.getByText('In Polish', { exact: true }).click();
  await language.getByRole('textbox').fill('With all diacritics.');
  await expect(chosen(language)).toHaveCount(1);
  await expect(choices(question(page, 'Which file?'), /./)).toHaveCount(0);
  await question(page, 'Which file?').getByRole('textbox').fill('farewell.txt');
  // A person can change their mind.
  await question(page, 'Which licence?').getByText('MIT terms').click();
  await question(page, 'Which licence?').getByText('Public domain').click();
  await expect(chosen(page)).toHaveCount(2);
  await send(page).click();

  await expect(page.getByRole('article').filter({ hasText: 'With all diacritics.' })).toContainText('Ann Nowak');
  await expect(question(page, 'Which language?')).toHaveCount(0);
  expect(writes).toEqual([{ key: expect.stringMatching(/^.{1,200}$/), body: { target: 'R2', answers } }]);
});

test('unanswered-questions-ask-first', async ({ page }) => {
  await answer(page, pageWith(round));
  const writes = await decides(page, 'W-3/answers', () => accepted);
  await page.goto('/work-items/W-3');
  await expect(question(page, 'Which language?')).toBeVisible();
  await question(page, 'Which language?').getByText('In Polish', { exact: true }).click();
  // Blanks are no answer.
  await question(page, 'Which file?').getByRole('textbox').fill('  ');
  await send(page).click();

  await expect(dialog(page)).toContainText(/unanswered|not answered|without an answer|open/i);
  await dialog(page)
    .getByRole('button', { name: /cancel|back/i })
    .click();
  await expect(dialog(page)).toHaveCount(0);
  await expect(chosen(question(page, 'Which language?'))).toHaveCount(1);
  expect(writes, 'the writes before the person confirmed').toEqual([]);

  await send(page).click();
  await dialog(page).getByRole('button', { name: /send/i }).click();
  await expect(dialog(page)).toHaveCount(0);
  await expect
    .poll(() => writes.map(({ body }) => body))
    .toEqual([{ target: 'R2', answers: [{ question: 'q-language', option: 'pl' }] }]);
});

test('a comment, an instruction, and an amendment are written on the page', async ({ page }) => {
  await answer(page, pageWith(steered));
  await page.goto('/work-items/W-3');
  for (const { path, field, body, entry } of [
    {
      path: 'W-3/comments',
      field: 'Comment',
      body: { text: 'Thank you.' },
      entry: { kind: 'message', at, author: ann, text: 'Thank you.' },
    },
    {
      path: 'W-3/steering',
      field: 'Instruction',
      body: { text: 'Keep it short.' },
      entry: { kind: 'steering', at, author: ann, reference: 'A2', text: 'Keep it short.' },
    },
    {
      path: 'W-3/amendments',
      field: 'Amendment',
      body: { target: 'A1', text: 'Leave it as it is.' },
      entry: { kind: 'amendment', at, author: ann, reference: 'A3', target: 'A1', text: 'Leave it as it is.' },
    },
  ] satisfies {
    path: string;
    field: string;
    body: { target?: string; text: string };
    entry: Schemas['TimelineEntry'];
  }[]) {
    const writes = await decides(page, path, async () => {
      await answer(page, pageWith(steered, entry));
      return accepted;
    });
    if (field === 'Amendment') {
      await page.getByRole('button', { name: 'Amend A1' }).click();
    }
    const text = page.getByRole('textbox', { name: field });
    await expect(text).toBeVisible();
    await text.fill(body.text);
    await page.getByRole('button', { name: `Send ${field.toLowerCase()}` }).click();

    await expect(page.getByRole('article').filter({ hasText: body.text })).toContainText('Ann Nowak');
    expect(writes.map((write) => write.body)).toEqual([body]);
    // What was sent is not sent once more by accident.
    await expect(page.getByRole('textbox').filter({ hasText: body.text })).toHaveCount(0);
  }
});

test('a refused write tells why and keeps the text', async ({ page }) => {
  const reason = 'No work is active on the Work Item, so no agent would read this.';
  await answer(page, pageWith(steered, round));
  for (const path of ['comments', 'steering', 'amendments', 'answers']) {
    await decides(page, `W-3/${path}`, () => ({ accepted: false, reason }));
  }
  for (const field of ['Comment', 'Instruction', 'Amendment']) {
    await page.goto('/work-items/W-3');
    if (field === 'Amendment') {
      await page.getByRole('button', { name: 'Amend A1' }).click();
    }
    const text = page.getByRole('textbox', { name: field });
    await expect(text).toBeVisible();
    await text.fill('Keep it short.');
    await page.getByRole('button', { name: `Send ${field.toLowerCase()}` }).click();
    await expect(page.getByRole('alert')).toContainText(reason);
    await expect(text).toHaveValue('Keep it short.');
  }

  await page.goto('/work-items/W-3');
  for (const [text, given] of [
    ['Which language?', 'In Polish.'],
    ['Which file?', 'farewell.txt'],
    ['Which licence?', 'Any.'],
  ] as const) {
    await question(page, text).getByRole('textbox').fill(given);
  }
  await send(page).click();
  await expect(page.getByRole('alert')).toContainText(reason);
  await expect(question(page, 'Which file?').getByRole('textbox')).toHaveValue('farewell.txt');
});

test('a write that is sent again acts once and tells who acted first', async ({ page }) => {
  await answer(page, pageWith(steered));
  const writes = await decides(page, 'W-3/comments', (write) =>
    write === 1 ? 'lost' : { accepted: true, by: { kind: 'user', name: 'Carl Berg' } },
  );
  await page.goto('/work-items/W-3');
  const text = page.getByRole('textbox', { name: 'Comment' });
  await expect(text).toBeVisible();
  await text.fill('Thank you.');
  const button = page.getByRole('button', { name: 'Send comment' });
  await button.click();
  await expect(page.getByRole('alert')).toBeVisible();
  await expect(text).toHaveValue('Thank you.');

  await button.click();
  await expect(page.getByRole('main')).toContainText('Carl Berg');
  expect(writes).toHaveLength(2);
  expect(writes[0]?.key).toBeTruthy();
  expect(writes[1]).toEqual(writes[0]);
});

test('a double click acts once', async ({ page }) => {
  await answer(page, pageWith(steered));
  const writes = await decides(page, 'W-3/comments', async () => {
    await new Promise((resolve) => setTimeout(resolve, 300));
    return accepted;
  });
  await page.goto('/work-items/W-3');
  const text = page.getByRole('textbox', { name: 'Comment' });
  await expect(text).toBeVisible();
  await text.fill('Thank you.');
  await page.getByRole('button', { name: 'Send comment' }).dblclick();
  await expect(text).toHaveValue('');
  expect(new Set(writes.map(({ key }) => key)).size, 'the keys of the writes').toBe(1);
});

test.describe('at phone width', () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });

  /** Checks that nothing of the page is beside the screen. */
  const expectFits = (page: Page) =>
    expect
      .poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth))
      .toBeLessThanOrEqual(0);

  /** Checks that a finger can hit target, by the size that Apple's guidelines ask for. */
  const expectTouchable = async (target: Locator) => {
    const box = await target.boundingBox();
    expect(Math.round(box?.height ?? 0), `the height of ${target}`).toBeGreaterThanOrEqual(44);
  };

  test('the inbox leads to the round, which can be answered', async ({ page }) => {
    const long = 'internal/coordinator/repository/repositorytest/collaboration_integrity_r4_with_a_long_name.go';
    const asked = { ...round, text: `See \`${long}\` and https://code.example/${long}.` };
    const waits = { ...farewell, title: `Move ${long}` };
    await answer(page, {
      inbox: [{ work_item: waits, needed: [asked] }],
      pages: [{ work_item: waits, timeline: [asked], plan_revisions: [] }],
    });
    const writes = await decides(page, 'W-3/answers', () => accepted);
    await page.goto('/inbox');
    await expect(page.getByRole('main')).toContainText('Which language?');
    await expectFits(page);
    await page.getByRole('link', { name: 'Move' }).tap();
    await expect(page).toHaveURL(/\/work-items\/W-3(#|$)/);

    const language = question(page, 'Which language?');
    await expect(language).toBeVisible();
    await expectFits(page);
    await expectTouchable(language.getByRole('textbox'));
    await expectTouchable(send(page));
    const polish = language.getByText('In Polish', { exact: true });
    await expectTouchable(
      language
        .getByRole('button', { name: 'In Polish' })
        .or(language.locator('label', { has: page.getByText('In Polish', { exact: true }) })),
    );
    await polish.tap();
    await send(page).tap();
    await expect(dialog(page)).toBeInViewport({ ratio: 1 });
    await dialog(page).getByRole('button', { name: /send/i }).tap();
    await expect
      .poll(() => writes.map(({ body }) => body))
      .toEqual([{ target: 'R2', answers: [{ question: 'q-language', option: 'pl' }] }]);
  });
});
