import type { Locator, Page } from '@playwright/test';
import {
  accepted,
  buttonOf,
  close,
  column,
  commit,
  expectNoPanel,
  expectPanel,
  filledIn,
  main,
  noResume,
  panel,
  proposal,
  reopen,
  resume,
  type Shown,
  shows,
} from './acting';
import { answerWrites, expect, type Schemas } from './api';
import { contrasts } from './contrast';
import { test } from './events';
import { attempt, expectFits, minute, run, sizes } from './reading';

// Slice D5 of the redesign, the Review in its dialog (RD-14, RD-16, UI-Q26; redesign plan section 3.3), from the side column
// and from the panel of a completed Work Item. writes.spec.ts and liveEdges.spec.ts cover what the form decides.

const nothingStarts = 'no Stage of the Workflow delivery starts for it.';
const reviewable: Schemas['ActionList'] = {
  actions: [noResume, close],
  review_commit: commit,
  review_starts: [
    { verdict: 'approved', reason: nothingStarts },
    { verdict: 'changes_requested', stage: 'respond' },
    { verdict: 'commented', reason: nothingStarts },
  ],
};
const busy: Shown = {
  item: { state: 'running', active_stage: 'proofreading', change_proposal: proposal },
  timeline: [attempt(1, 0), ...run('proofreading', { from: 0 })],
  list: reviewable,
};
const completed: Shown = {
  item: { state: 'completed', change_proposal: proposal },
  timeline: [attempt(1, 0), ...run('proofreading', { from: 0, to: 9, outcome: 'approved', text: 'It is good.' })],
  more: { after_merge: 'closes' },
  list: { ...reviewable, actions: [resume, close] },
};

const dialog = (page: Page) => page.getByRole('dialog');
const giveReview = (page: Page) => buttonOf(column(page), 'Give a Review');
const askForChanges = (page: Page) => buttonOf(panel(page), 'Ask for changes');
const verdict = (page: Page, name: RegExp) => dialog(page).getByRole('radio', { name });
const text = (page: Page) => dialog(page).getByRole('textbox', { name: /^(text|review)/i });
const submit = (page: Page) => dialog(page).getByRole('button', { name: /submit|send/i });
const alone = { exact: true, name: 'Comment' } as const;

/** Writes a Review that approves, with a comment on a line. */
async function begin(page: Page): Promise<void> {
  await verdict(page, /approve/i).check();
  await text(page).fill('Greet them by name.');
  await dialog(page)
    .getByRole('button', { name: /add.*comment/i })
    .click();
  await dialog(page).getByRole('textbox', { name: /^file/i }).fill('docs/greeting.md');
  await dialog(page).getByLabel(/^line/i).fill('12');
  await dialog(page).getByRole('textbox', alone).fill('Say this in one sentence.');
}

/** Checks that the dialog has all that begin wrote, with the verdict that is chosen now. */
async function expectBegun(page: Page, chosen = /approve/i): Promise<void> {
  await expect(dialog(page)).toBeVisible();
  await expect(verdict(page, chosen)).toBeChecked();
  await expect(text(page)).toHaveValue('Greet them by name.');
  await expect(dialog(page).getByRole('textbox', { name: /^file/i })).toHaveValue('docs/greeting.md');
  await expect(dialog(page).getByLabel(/^line/i)).toHaveValue('12');
  await expect(dialog(page).getByRole('textbox', alone)).toHaveValue('Say this in one sentence.');
}

const comments = [
  { path: 'docs/greeting.md', start_line: 12, line: 12, side: 'after', text: 'Say this in one sentence.' },
];
const begun = (chosen: Schemas['Review']['verdict']) => ({
  verdict: chosen,
  text: 'Greet them by name.',
  commit,
  comments,
});

/** Closes the dialog by its own button, and not by one that sends. */
const closeByButton = (page: Page) =>
  dialog(page)
    .getByRole('button', { name: /^(close|cancel|back|done)/i })
    .first()
    .click();

/** Checks that opener has the focus again once the dialog is closed. */
async function expectClosed(page: Page, opener: Locator): Promise<void> {
  await expect(dialog(page)).toHaveCount(0);
  await expect(opener).toBeFocused();
}

for (const [size, viewport] of sizes) {
  test.describe(`on a ${size}`, () => {
    test.use({ viewport });

    test('review-draft-survives-closing', async ({ page, events }) => {
      await shows(page, busy);
      const writes = await answerWrites(page, 'The Code Host cannot be reached now.', accepted);
      await page.goto('/work-items/W-3');
      await expect(giveReview(page)).toBeEnabled();
      // Without a click there is no form.
      await expect(page.getByRole('radio')).toHaveCount(0);
      await expect(dialog(page)).toHaveCount(0);

      await giveReview(page).press('Enter');
      await expect(dialog(page)).toBeVisible();
      await expect(dialog(page).locator(':focus'), 'the focus goes into the dialog').toHaveCount(1);
      await expect(dialog(page)).toContainText(commit.slice(0, 12));
      for (const name of [/approve/i, /changes/i, /comment/i]) {
        await expect(verdict(page, name)).not.toBeChecked();
      }
      await begin(page);
      await expectFits(page);
      const box = await dialog(page).boundingBox();
      expect((box?.x ?? -1) >= 0 && (box?.x ?? 0) + (box?.width ?? 0) <= viewport.width, 'it fits the window').toBe(
        true,
      );

      await closeByButton(page);
      await expectClosed(page, giveReview(page));
      await giveReview(page).click();
      await expectBegun(page);
      await page.keyboard.press('Escape');
      await expectClosed(page, giveReview(page));

      // An update while it is closed, and one while the person writes.
      await expect.poll(events.open).toBe(1);
      const updated = (title: string, at: number): Shown => ({
        ...busy,
        item: { ...busy.item, title },
        timeline: [...(busy.timeline ?? []), { kind: 'refusal', at: minute(at), text: title }],
      });
      await shows(page, updated('Updated once', 3));
      await events.changed('W-3');
      await expect(page.getByRole('heading', { level: 1 })).toContainText('Updated once');
      await giveReview(page).click();
      await expectBegun(page);
      await text(page).focus();
      await text(page).evaluate((field: HTMLTextAreaElement) => field.setSelectionRange(2, 7));
      await shows(page, updated('Updated twice', 4));
      await events.changed('W-3');
      await expect(page.locator('h1')).toContainText('Updated twice');
      await expectBegun(page);
      await expect(text(page)).toBeFocused();
      expect(
        await text(page).evaluate((field: HTMLTextAreaElement) => [field.selectionStart, field.selectionEnd]),
      ).toEqual([2, 7]);
      expect(writes, 'what was sent before the click').toEqual([]);

      // A Review whose answer was lost says so where the person is, and stays the same one after another look at the page.
      await submit(page).scrollIntoViewIfNeeded();
      await submit(page).click();
      await expect(dialog(page).getByRole('alert')).toContainText('The Code Host cannot be reached now.');
      await page.keyboard.press('Escape');
      await expectClosed(page, giveReview(page));
      await giveReview(page).click();
      await expectBegun(page);
      await submit(page).click();
      await expect(page.getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' })).toBeVisible();
      const review = { path: '/api/work-items/W-3/reviews', key: writes[0]?.key, body: begun('approved') };
      expect(writes).toEqual([review, review]);
      expect(writes[0]?.key).toMatch(/\S/);

      // What was given is no draft any more, whether the dialog closed by itself or not.
      await expect(async () => {
        if (!(await dialog(page).isVisible())) {
          await giveReview(page).click({ timeout: 500 });
        }
        await expect(text(page)).toHaveValue('', { timeout: 500 });
      }).toPass({ timeout: 10_000 });
      await expect(dialog(page).getByRole('textbox', alone)).toHaveCount(0);
    });

    test('changes-asked-from-panel', async ({ page }) => {
      await shows(page, completed);
      const writes = await answerWrites(page, accepted);
      await page.goto('/work-items/W-3');
      await expectPanel(page, 'Merge Pull Request #382');
      await askForChanges(page).press('Enter');
      await expect(verdict(page, /changes/i)).toBeChecked();
      await expect(dialog(page).locator(':focus'), 'the focus goes into the dialog').toHaveCount(1);
      await expect(text(page)).toHaveValue('');
      await expect(dialog(page).getByText(/\brespond\b/)).toBeVisible();
      await page.keyboard.press('Escape');
      await expectClosed(page, askForChanges(page));

      // It is the same draft as that of "Give a Review", of which it changes the verdict alone.
      await giveReview(page).click();
      await expect(verdict(page, /changes/i)).toBeChecked();
      await begin(page);
      await closeByButton(page);
      await expectClosed(page, giveReview(page));
      await askForChanges(page).click();
      await expectBegun(page, /changes/i);
      await expectFits(page);
      expect(writes, 'what was sent before the click').toEqual([]);
      await submit(page).click();
      await expect
        .poll(() => writes)
        .toEqual([
          {
            path: '/api/work-items/W-3/reviews',
            key: expect.stringMatching(/^.{1,200}$/),
            body: begun('changes_requested'),
          },
        ]);
    });
  });
}

for (const { what, start, says } of [
  {
    what: 'a Stage at once',
    start: { stage: 'respond' },
    says: [/\brespond\b/],
  },
  {
    what: 'a Stage after another one',
    start: { stage: 'respond', note: 'the Stage `respond` starts once the Stage `fix` has ended.' },
    says: ['the Stage respond starts once the Stage fix has ended.'],
  },
  {
    what: 'no Stage, but it stops the work',
    start: { warning: 'the Stage `respond` used up its runs, so this moves the work to Human Handoff.' },
    says: ['the Stage respond used up its runs, so this moves the work to Human Handoff.'],
  },
  {
    what: 'nothing',
    start: { reason: 'no Stage of the Workflow `delivery` starts for a Review that asks for changes.' },
    says: ['no Stage of the Workflow delivery starts for a Review that asks for changes.'],
  },
]) {
  test(`changes-asked-from-panel says what the Review starts: ${what}`, async ({ page }) => {
    const starts: Schemas['ReviewStart'][] = [
      { verdict: 'approved', reason: nothingStarts },
      { verdict: 'changes_requested', ...start },
      { verdict: 'commented', reason: nothingStarts },
    ];
    await shows(page, {
      ...completed,
      list: { ...completed.list, actions: [resume, close], review_commit: commit, review_starts: starts },
    });
    const writes = await answerWrites(page);
    await page.goto('/work-items/W-3');
    await expectPanel(page, 'Merge Pull Request #382');
    await askForChanges(page).click();
    await expect(verdict(page, /changes/i)).toBeChecked();
    for (const words of says) {
      await expect(dialog(page).getByText(words).first()).toBeVisible();
    }
    expect(writes).toEqual([]);
  });
}

for (const { what, list, says } of [
  {
    what: 'nobody can tell the commit',
    list: { actions: [close], review_unavailable: 'the Code Host cannot be reached now. Try again later.' },
    says: 'the Code Host cannot be reached now. Try again later.',
  },
  // The API gives no reason, so the page has one of its own.
  { what: 'there is nothing to review', list: { actions: [close] } },
  { what: 'the actions could not be read', list: { unreachable: 'It failed in Omnigrex.' } },
] as { what: string; list: NonNullable<Shown['list']>; says?: string }[]) {
  test(`changes-asked-from-panel is disabled with the reason when ${what}`, async ({ page }) => {
    await shows(page, { ...completed, list });
    await page.goto('/work-items/W-3');
    await expectPanel(page, 'Merge Pull Request #382');
    await expect(askForChanges(page)).toBeDisabled();
    await expect(askForChanges(page)).toHaveAccessibleDescription(says ?? /\w+ \w+ \w+/);
    const told = await askForChanges(page).evaluate((button) =>
      (button.getAttribute('aria-describedby') ?? '')
        .split(' ')
        .every((id) => document.getElementById(id)?.checkVisibility()),
    );
    expect(told, 'whether a person sees the reason, too').toBe(true);
    // The merge is what is left all the same.
    await expect(panel(page).getByRole('link', { name: 'Open Pull Request #382' })).toBeVisible();
  });
}

test('review-draft-survives-closing also when no Review can be given any more', async ({ page, events }) => {
  await shows(page, busy);
  await page.goto('/work-items/W-3');
  await expect(giveReview(page)).toBeEnabled();
  await giveReview(page).click();
  await begin(page);
  await page.keyboard.press('Escape');
  await expectClosed(page, giveReview(page));
  await expect.poll(events.open).toBe(1);
  await shows(page, {
    item: { state: 'closed', title: 'Closed' },
    timeline: busy.timeline,
    list: { actions: [reopen] },
  });
  await events.changed('W-3');
  await expect(buttonOf(column(page), 'Reopen')).toBeVisible();
  await expectNoPanel(page);
  await giveReview(page).click();
  await expectBegun(page);
  await expect(dialog(page)).toContainText(/closed/i);

  // Without a draft there is nothing to open.
  await page.reload();
  await expect(buttonOf(column(page), 'Reopen')).toBeVisible();
  await expect(main(page).getByRole('button', { name: 'Give a Review' })).toHaveCount(0);
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`the dialog of a Review can be read, and has at most one filled button, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    await shows(page, busy);
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      await page.goto('/work-items/W-3');
      await expect(giveReview(page)).toBeEnabled();
      await giveReview(page).click();
      await begin(page);
      const inside = ['dialog', '[role=dialog]'].flatMap((root) => [root, `${root} *`]).join();
      const { texts } = await contrasts(page, inside);
      expect(texts.map((one) => one.text).join(' ')).toMatch(/approve.*changes/is);
      expect(
        texts.filter(({ contrast }) => contrast < 4.5),
        `the texts with too little contrast on a ${size}`,
      ).toEqual([]);
      const filled = await filledIn(dialog(page));
      expect(filled.length, 'the filled buttons').toBeLessThanOrEqual(1);
      if (size === 'phone') {
        for (const control of await dialog(page).getByRole('button').all()) {
          const { height } = (await control.boundingBox()) ?? { height: 0 };
          expect(Math.round(height), `the height of ${control}`).toBeGreaterThanOrEqual(44);
        }
      }
    }
  });
}
