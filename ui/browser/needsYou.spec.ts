import type { Locator, Page } from '@playwright/test';
import {
  accepted,
  buttonOf,
  close,
  column,
  commit,
  declared,
  expectDraft,
  expectHindered,
  expectNoPanel,
  expectPanel,
  filledIn,
  handoff,
  main,
  noResume,
  noteOf,
  panel,
  proposal,
  reopen,
  resume,
  type Shown,
  shows,
  withoutSpaces,
} from './acting';
import { answer, answerWrites, decides, expect, type Schemas } from './api';
import { contrasts } from './contrast';
import { test } from './events';
import {
  ann,
  attempt,
  expectFits,
  expectOnlyLines,
  expectWhole,
  long,
  minute,
  pageOf,
  placesOf,
  run,
  sizes,
  timelineOf,
  toggleIn,
  words,
} from './reading';

// Slice D5 of the redesign, the panel "Needs you" on the page of a Work Item (RD-7, RD-14, RD-16; redesign plan section
// 3.3): the Human Handoff, the question round, the merge, and what is left after it. choosing.spec.ts covers the choice of
// an idle Work Item, sideColumn.spec.ts what a person can do besides, and reviewDialog.spec.ts the Review.

const nothing = 'Nothing needs you now.';
const blocked = 'The agent is blocked and needs a person.';
const takeOver = /resume|take over|unblock|decide|needs you/i;

/** A Work Item whose agent was blocked, and told so at length. */
const stopped: Shown = {
  item: { state: 'human_handoff' },
  timeline: [
    attempt(1, 0),
    ...run('drafting', { from: 0, to: 34, outcome: 'blocked', text: long('report') }),
    handoff(34, blocked, `Stage drafting declared blocked: ${long('report')}`),
  ],
  list: { actions: [resume, close] },
};
/** The same one once somebody resumed it. */
const resumed: Shown = {
  item: { state: 'running', active_stage: 'drafting', title: 'Resumed' },
  timeline: [...(stopped.timeline ?? []), attempt(2, 50), ...run('drafting', { from: 50 })],
  list: { actions: [noResume, close] },
};

const asked = (open?: boolean): Schemas['TimelineEntry'] => ({
  kind: 'question_round',
  at: minute(5),
  author: { kind: 'agent', name: 'developer' },
  reference: 'R1',
  text: 'Two things are open.',
  open,
  questions: [
    {
      id: 'q-tone',
      text: 'Which tone?',
      options: [
        { id: 'warm', label: 'A warm one' },
        { id: 'plain', label: 'A plain one' },
      ],
      recommended: 'plain',
    },
    { id: 'q-file', text: 'Which file?' },
  ],
});
const answers: Schemas['Answer'][] = [
  { question: 'q-tone', option: 'warm', text: 'But short.' },
  { question: 'q-file', text: 'farewell.txt' },
];
const waits: Shown['item'] = { state: 'waiting_for_input', active_stage: 'drafting' };
const waiting: Shown = { item: waits, timeline: [attempt(1, 0), ...run('drafting', { from: 0 }), asked(true)] };
const answered: Shown = {
  item: waits,
  timeline: [
    attempt(1, 0),
    ...run('drafting', { from: 0 }),
    asked(),
    { kind: 'answer', at: minute(9), author: ann, reference: 'A1', target: 'R1', answers },
  ],
};

/** A Work Item whose Workflow ended with an open Change Proposal. */
const completed: Shown = {
  item: { state: 'completed', change_proposal: proposal, ci_outcome: 'passed' },
  timeline: [
    attempt(1, 0),
    ...run('drafting', { from: 0, to: 34, outcome: 'published', text: long('draft') }),
    ...run('checks', { from: 34, to: 40, outcome: 'passed' }),
    ...run('proofreading', { from: 40, to: 48, outcome: 'approved', text: long('report') }),
    { kind: 'attempt_completed', at: minute(48), attempt: 1 },
  ],
  more: { after_merge: 'closes' },
  list: {
    actions: [resume, close],
    review_commit: commit,
    review_starts: [{ verdict: 'changes_requested', stage: 'respond' }],
  },
  starts: [{ name: 'delivery', admissible: true, key: 'start-1' }],
};

const question = (page: Page, text: string) => panel(page).getByRole('group', { name: text });

for (const [size, viewport] of sizes) {
  test.describe(`on a ${size}`, () => {
    test.use({ viewport });

    test('handoff-resumed-from-panel', async ({ page }) => {
      await shows(page, stopped);
      const writes = await answerWrites(page, accepted);
      await page.goto('/work-items/W-3');
      await expectPanel(page, takeOver);
      // All that a person needs for the decision is there, and the timeline has the beginning of the report as ever.
      await expect(panel(page)).toContainText(blocked);
      await expectWhole(panel(page), 'report');
      await expectOnlyLines(timelineOf(page), 'report', 2);
      const button = main(page).getByRole('button', { name: 'Resume' });
      await expect(button, 'the ways to resume').toHaveCount(1);
      await expect(buttonOf(panel(page), 'Resume')).toHaveAccessibleDescription(/\bdrafting\b/);
      expect(await filledIn(panel(page)), 'the filled buttons of the panel').toEqual(['Resume']);
      await expect(buttonOf(column(page), 'Close')).toBeVisible();
      await expectFits(page);

      await noteOf(panel(page)).fill('Call it *welcome.txt*.');
      expect(writes, 'what was sent before the click').toEqual([]);
      await shows(page, resumed);
      await button.press('Enter');
      await expect
        .poll(() => writes)
        .toEqual([{ path: '/api/work-items/W-3/resume', key: 'resume-1', body: { note: 'Call it *welcome.txt*.' } }]);
      await expect(page.getByRole('heading', { level: 1 })).toContainText('Resumed');
      await expectNoPanel(page);
      await expect(page.getByText(nothing)).toHaveCount(1);
      await expect(noteOf(main(page))).toHaveCount(0);
    });

    test('round-answered-from-panel', async ({ page }) => {
      await shows(page, waiting);
      const writes = await decides(page, 'W-3/answers', async () => {
        await shows(page, answered);
        return accepted;
      });
      await page.goto('/work-items/W-3');
      await expectPanel(page, 'Answer the developer');
      await expect(panel(page)).toContainText('Two things are open.');
      await expect(question(page, 'Which tone?').getByRole('button')).toHaveText([/A warm one/, /A plain one.*recom/i]);
      const send = main(page).getByRole('button', { name: 'Send answers' });
      await expect(send, 'the ways to answer').toHaveCount(1);
      expect(await filledIn(panel(page)), 'the filled buttons of the panel').toEqual(['Send answers']);
      await expectFits(page);

      // The timeline tells what was asked, and has no second form for it.
      const entry = timelineOf(page).getByRole('article').filter({ hasText: 'Two things are open.' });
      await expect(entry).toHaveCount(1);
      await expect(entry).toContainText('Which tone?');
      await expect(entry).toContainText('A warm one');
      await expect(entry).toContainText('Which file?');
      await expect(timelineOf(page).getByRole('textbox')).toHaveCount(0);
      await expect(entry.getByRole('button')).toHaveCount(0);

      await question(page, 'Which tone?').getByRole('button', { name: 'A warm one' }).click();
      await question(page, 'Which tone?').getByRole('textbox').fill('But short.');
      await question(page, 'Which file?').getByRole('textbox').fill('farewell.txt');
      expect(writes, 'what was sent before the click').toEqual([]);
      await send.click();
      await expectNoPanel(page);
      await expect(page.getByText('Question answered', { exact: true })).toBeVisible();
      await expect(page.getByText(nothing)).toHaveCount(1);
      await expect(timelineOf(page).getByRole('article').filter({ hasText: 'But short.' })).toContainText('Ann Nowak');
      await expect(entry).toContainText('Which tone?');
      expect(writes).toEqual([{ key: expect.stringMatching(/^.{1,200}$/), body: { target: 'R1', answers } }]);
    });

    test('merge-is-what-is-left', async ({ page }) => {
      await shows(page, completed);
      await page.goto('/work-items/W-3');
      await expectPanel(page, 'Merge Pull Request #382');
      // What the last Stage reported, shortened as in the timeline, and nothing of the ones before.
      await expect(panel(page)).toContainText('proofreading');
      await expectOnlyLines(panel(page), 'report', 2);
      await expect(panel(page)).not.toContainText('draft1');
      await toggleIn(panel(page)).click();
      await expectWhole(panel(page), 'report');

      await expect(panel(page)).toContainText(/\bCI\b[^.]*passed|passed[^.]*\bCI\b/i, { useInnerText: true });
      await expect(panel(page)).toContainText(/Omnigrex (then )?closes/);
      // Only the Code Host knows whether it can be merged.
      await expect(panel(page)).not.toContainText(
        /(can|may) (now )?be merged|ready to (be )?merge|mergeable|conflict/i,
      );

      const merge = panel(page).getByRole('link', { name: 'Open Pull Request #382' });
      await expect(merge).toHaveAttribute('href', proposal.url);
      await expect(merge).toHaveAttribute('target', '_blank');
      await expect(merge).toHaveAccessibleDescription(/leaves Omnigrex/i);
      await expect(merge.locator('svg'), 'the icon of a link that leaves Omnigrex').toHaveCount(1);
      expect(await filledIn(panel(page)), 'a link is not filled').not.toContain('Open Pull Request #382');
      await expect(buttonOf(panel(page), 'Ask for changes')).toBeEnabled();

      // The other ways on are not the usual ones.
      for (const name of [/^resume/i, /^close/i, /start a workflow/i]) {
        const way = (within: ReturnType<typeof main>) =>
          within.getByRole('button', { name }).or(within.getByRole('heading', { name }));
        await expect(way(column(page)).first(), `${name} in the side column`).toBeVisible();
        await expect(way(panel(page)), `${name} in the panel`).toHaveCount(0);
      }
      await expectFits(page);
    });
  });
}

test('handoff-resumed-from-panel: without a report the panel says why the work stopped', async ({ page }) => {
  await shows(page, {
    ...stopped,
    timeline: [
      attempt(1, 0),
      ...run('drafting', { from: 0, to: 34 }),
      handoff(34, 'The run of the agent failed.', 'The process ended with the code 137.'),
    ],
  });
  await page.goto('/work-items/W-3');
  await expectPanel(page, takeOver);
  await expect(panel(page).getByText('The run of the agent failed.')).toBeVisible();
  await expect(panel(page).getByText('The process ended with the code 137.')).toBeVisible();
  await expect(panel(page)).not.toContainText(/undefined|null/);
  await expect(buttonOf(panel(page), 'Resume')).toBeEnabled();
});

test('inadmissible-action-shows-reason in the panel, for a resume', async ({ page, events }) => {
  const reason = 'a Turn of the ended Attempt 1 is still finishing. Try again once it has finished.';
  await shows(page, { ...stopped, list: { actions: [{ ...noResume, reason }, close] } });
  await page.goto('/work-items/W-3');
  await expectPanel(page, takeOver);
  await expectHindered(buttonOf(panel(page), 'Resume'), reason);
  await expect(noteOf(main(page))).toHaveCount(0);

  await expect.poll(events.open).toBe(1);
  await shows(page, { ...stopped, timeline: [...(stopped.timeline ?? []), handoff(35, blocked)] });
  await events.changed('W-3');
  await expect(buttonOf(panel(page), 'Resume')).toBeEnabled();
  await expect(noteOf(panel(page))).toBeVisible();
});

test('the panel comes and goes with what the Work Item needs, on the open page', async ({ page, events }) => {
  await shows(page, resumed);
  await page.goto('/work-items/W-3');
  await expectNoPanel(page);
  await expect.poll(events.open).toBe(1);
  for (const [shown, heading] of [
    [waiting, 'Answer the developer'],
    [answered, undefined],
    [stopped, takeOver],
    [resumed, undefined],
    [completed, 'Merge Pull Request #382'],
  ] as const) {
    await shows(page, shown);
    await events.changed('W-3');
    await (heading ? expectPanel(page, heading) : expectNoPanel(page));
  }
});

for (const [what, shown] of Object.entries<Shown>({
  'an agent works': resumed,
  'a Stage waits for CI': { item: { active_stage: 'checks', stage_waits: { for: 'checks' } } },
  'an answered question waits for its agent': answered,
  // Omnigrex took the answer from the conversation, so the question never opened.
  'a question was answered before the agent asked it': {
    item: waits,
    timeline: [attempt(1, 0), ...run('drafting', { from: 0 }), ...(answered.timeline ?? []).slice(2).reverse()],
  },
  'it completed without a Change Proposal': { item: { state: 'completed' }, list: { actions: [resume, close] } },
  'it is cancelled': { item: { state: 'cancelled' }, list: { actions: [resume, close] } },
  'it is closed': { item: { state: 'closed' }, list: { actions: [reopen] } },
  'it is dormant': { item: { state: 'dormant' }, list: { actions: [resume, close] } },
  'no Workflow was started': { item: { state: 'not_started', workflow: undefined, started_at: undefined } },
})) {
  test(`nothing asks a person to act while ${what}`, async ({ page }) => {
    await shows(page, shown);
    await page.goto('/work-items/W-3');
    await expectNoPanel(page);
    await expect(main(page).getByRole('button', { name: /^(close|reopen)$/i })).toHaveCount(1);
  });
}

for (const { ci, says } of [
  { ci: 'failed', says: /\bCI\b[^.]*failed|failed[^.]*\bCI\b/i },
  { ci: 'timed_out', says: /\bCI\b[^.]*timed out|timed out[^.]*\bCI\b/i },
  { ci: undefined, says: undefined },
] as const) {
  test(`merge-is-what-is-left, with ${ci ? `a CI that ${ci}` : 'no CI'} and a Work Item that stays open`, async ({
    page,
  }) => {
    const timeline = (completed.timeline ?? []).filter(({ stage }) => stage !== 'checks');
    await shows(page, {
      ...completed,
      timeline,
      item: { ...completed.item, ci_outcome: ci },
      more: { after_merge: 'stays_open' },
    });
    await page.goto('/work-items/W-3');
    await expectPanel(page, 'Merge Pull Request #382');
    await expect(panel(page)).toContainText(/stays open/i);
    await expect(panel(page)).not.toContainText(/Omnigrex (then )?closes/);
    if (says) {
      await expect(panel(page)).toContainText(says, { useInnerText: true });
    } else {
      await expect(panel(page)).not.toContainText(/\bCI\b|undefined/, { useInnerText: true });
    }
  });
}

for (const state of ['idle', 'waiting_for_input', 'human_handoff'] as const) {
  test(`merged-work-needs-only-closing: ${state}`, async ({ page }) => {
    const reason = 'the Change Proposal of the Work Item was merged, so no agent works on it again.';
    const { timeline = [] } = { idle: choice, waiting_for_input: waiting, human_handoff: stopped }[state];
    await shows(page, {
      item: { state, merged: true, change_proposal: proposal },
      timeline: timeline.map((entry) => ({ ...entry, ...(entry.open && { open: undefined }) })),
      list: {
        actions: [
          declared('publish'),
          declared('redraft', { admissible: false, merged: true, reason }),
          { ...noResume, merged: true, reason },
          close,
        ],
        review_commit: commit,
        review_unread: reason,
        review_starts: [{ verdict: 'approved', stage: 'publish' }],
      },
    });
    const writes = await answerWrites(page, accepted);
    await page.goto('/work-items/W-3');
    await expectPanel(page, /\bclose\b/i);
    await expect(panel(page)).toContainText(/\bno agent\b/i, { useInnerText: true });
    // In place of an answer, a choice, or a resume.
    await expect(main(page).getByRole('button', { name: 'Send answers' })).toHaveCount(0);
    await expect(panel(page).getByRole('button', { name: /resume|publish|redraft|review|changes/i })).toHaveCount(0);
    await expect(panel(page).getByRole('textbox')).toHaveCount(0);
    await expect(page.getByText(nothing)).toHaveCount(0);

    // What is still possible stands in the side column, and what is not says why.
    await expect(buttonOf(column(page), 'redraft')).toBeDisabled();
    await expect(buttonOf(column(page), 'redraft')).toHaveAccessibleDescription(/was merged/);
    await expect(main(page).getByRole('button', { name: /^close/i }), 'the ways to close').toHaveCount(1);
    await buttonOf(column(page), 'publish').click();
    await expect
      .poll(() => writes)
      .toEqual([{ path: '/api/work-items/W-3/actions/publish', key: 'publish-1', body: {} }]);
  });
}

test('answers that somebody else gave first stay with the person, who learns who it was', async ({ page }) => {
  await shows(page, waiting);
  await decides(page, 'W-3/answers', async () => {
    await shows(page, answered);
    return { accepted: true, by: { kind: 'user', name: 'Carl Berg' }, repeated: 'by_somebody_else' };
  });
  await page.goto('/work-items/W-3');
  await expectPanel(page, 'Answer the developer');
  await question(page, 'Which tone?').getByRole('button', { name: 'A plain one' }).click();
  await question(page, 'Which file?').getByRole('textbox').fill('goodbye.txt');
  await panel(page).getByRole('button', { name: 'Send answers' }).click();
  await expectNoPanel(page);
  await expect(page.getByRole('status').filter({ hasText: 'Carl Berg' })).toBeVisible();
  // What they chose and wrote stands beside the sentence that it is too late.
  await expect(main(page).getByText(/not wait for an answer any more|not possible|too late/i)).toBeVisible();
  const mine = (text: string) => main(page).getByRole('group', { name: text });
  await expect(mine('Which file?').getByRole('textbox')).toHaveValue('goodbye.txt');
  await expect(mine('Which tone?').getByRole('button', { pressed: true })).toHaveText(/A plain one/);
});

test('"Answer" on Home and in the header leads to the panel, and the address of the round to the timeline', async ({
  page,
}) => {
  const talk = Array.from({ length: 30 }, (_, index) => ({
    kind: 'message' as const,
    at: minute(1),
    author: ann,
    text: `Remark ${index + 1}.\n\nAnd more.`,
  }));
  const timeline = [...talk, ...(waiting.timeline ?? []), ...talk];
  await answer(page, {
    pages: [pageOf(waits, timeline)],
    inbox: [{ work_item: pageOf(waits).work_item, needed: [asked(true)] }],
    actions: { 'W-3': { actions: [close] } },
  });
  for (const [, viewport] of sizes) {
    await page.setViewportSize(viewport);
    await page.goto('/');
    await page.getByRole('link', { name: 'Answer', exact: true }).click();
    await expect(page).toHaveURL('/work-items/W-3#actions');
    await expectPanel(page, 'Answer the developer');
    const heading = panel(page).getByRole('heading', { name: 'Answer the developer' });
    await expect(heading).toBeInViewport();

    await page.goto('/work-items/W-3#R1');
    const entry = timelineOf(page).getByRole('article').filter({ hasText: 'Which tone?' });
    await expect(page.locator(':target').and(entry)).toBeInViewport();
    await page.evaluate(() => window.scrollTo(0, 0));
    await main(page)
      .getByRole('link', { name: /^Answer/ })
      .click();
    await expect(page).toHaveURL('/work-items/W-3#actions');
    await expect(heading).toBeInViewport();
  }
});

test('without a panel the address leads to the actions in the side column, which is last on a phone', async ({
  page,
}) => {
  await shows(page, { ...resumed, more: { description: long('text') } });
  for (const [, viewport] of sizes) {
    await page.setViewportSize(viewport);
    await page.goto('/work-items/W-3#actions');
    await expect(buttonOf(column(page), 'Close')).toBeInViewport();
    await expectNoPanel(page);
  }
});

const choice: Shown = {
  item: { state: 'idle' },
  timeline: [attempt(1, 0), ...run('drafting', { from: 0, to: 34, outcome: 'published', text: long('report') })],
  list: { actions: [declared('implement', { input: 'optional' }), declared('replan', { input: 'required' }), close] },
};

/** Where the one element of part stands on the page, once it is there. */
async function placeOf(part: Locator) {
  await expect(part).toBeVisible();
  const [place] = await placesOf(part);
  if (!place) {
    throw new Error(`${part} has no place`);
  }
  return place;
}

for (const [what, shown, heading] of [
  ['a Human Handoff', stopped, takeOver],
  ['a question round', waiting, 'Answer the developer'],
  ['a choice', choice, 'Choose how to go on'],
  ['a merge', completed, 'Merge Pull Request #382'],
] as const) {
  test(`the panel of ${what} stands before the timeline, and the side column beside them or last`, async ({ page }) => {
    await shows(page, shown);
    for (const [size, viewport] of sizes) {
      await page.setViewportSize(viewport);
      await page.goto('/work-items/W-3');
      await expectPanel(page, heading);
      const [needs, timeline, comment, details] = [
        await placeOf(panel(page)),
        await placeOf(timelineOf(page)),
        await placeOf(main(page).getByRole('textbox', { name: /comment/i })),
        await placeOf(column(page)),
      ];
      expect(needs.bottom, 'the panel before the timeline').toBeLessThanOrEqual(timeline.top);
      expect(timeline.bottom, 'the comment box after the timeline').toBeLessThanOrEqual(comment.top);
      if (size === 'phone') {
        expect(details.top, 'the side column last').toBeGreaterThanOrEqual(comment.bottom);
      } else {
        expect(details.left, 'the side column beside the panel').toBeGreaterThanOrEqual(needs.right);
      }
      await expectFits(page);
    }
  });
}

test('no panel and no action is wider than the page, whatever its names are', async ({ page }) => {
  const long = 'internal/coordinator/repository/repositorytest/collaboration_integrity_with_a_long_name.go';
  const name = 'proofread_every_translated_guide_again';
  const said = `See \`${long}\` and ${long}.`;
  const all = {
    actions: [
      declared(name, { input: 'optional', description: said, warning: said }),
      declared('publish', { admissible: false, reason: said }),
      close,
    ],
  };
  for (const [shown, heading] of [
    [{ ...choice, list: all }, 'Choose how to go on'],
    [{ ...stopped, timeline: [attempt(1, 0), handoff(34, long, said)], list: all }, takeOver],
    [{ ...resumed, list: all }, undefined],
  ] as [Shown, string | RegExp | undefined][]) {
    await shows(page, shown);
    for (const [, viewport] of sizes) {
      await page.setViewportSize(viewport);
      await page.goto('/work-items/W-3');
      await (heading ? expectPanel(page, heading) : expectNoPanel(page));
      await expect(main(page).getByRole('button', { name, exact: true })).toBeVisible();
      await expectFits(page);
    }
  }
});

for (const colorScheme of ['light', 'dark'] as const) {
  test(`the panel can be read, and its controls have room for a finger, ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    for (const [shown, heading, says] of [
      [stopped, takeOver, [blocked, 'Resume', words('report', 3)]],
      [waiting, 'Answer the developer', ['Which tone?', 'A warm one', 'Send answers']],
      [choice, 'Choose how to go on', ['implement', 'This is what replan does.']],
      [completed, 'Merge Pull Request #382', ['Open Pull Request #382', 'Ask for changes']],
    ] as const) {
      await shows(page, shown);
      for (const [size, viewport] of sizes) {
        await page.setViewportSize(viewport);
        await page.goto('/work-items/W-3');
        await expectPanel(page, heading);
        const { texts, light } = await contrasts(page, 'main, main *');
        const measured = withoutSpaces(texts.map(({ text }) => text).join());
        for (const text of says) {
          expect(measured).toContain(withoutSpaces(text));
        }
        expect(
          texts.filter(({ contrast }) => contrast < 4.5),
          `the texts of ${heading} with too little contrast on a ${size}`,
        ).toEqual([]);
        expect(light, 'whether the text is darker than the page').toBe(colorScheme === 'light');
        if (size === 'phone') {
          const controls = panel(page).getByRole('button').or(panel(page).getByRole('link'));
          for (const control of [...(await controls.all()), ...(await panel(page).getByRole('textbox').all())]) {
            const { height } = (await control.boundingBox()) ?? { height: 0 };
            expect(Math.round(height), `the height of ${control}`).toBeGreaterThanOrEqual(44);
          }
        }
      }
    }
  });
}

test('a note stays beside the reason when somebody else resumes the work first', async ({ page, events }) => {
  await shows(page, stopped);
  await page.goto('/work-items/W-3');
  await expectPanel(page, takeOver);
  await noteOf(panel(page)).fill('Call it welcome.txt.');
  await expect.poll(events.open).toBe(1);
  await shows(page, resumed);
  await events.changed('W-3');
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Resumed');
  await expectNoPanel(page);
  await expect(noteOf(main(page))).toHaveValue('Call it welcome.txt.');
  await expectHindered(main(page).getByRole('button', { name: 'Resume' }), 'the work is active.');
});

for (const { what, result, says, keys } of [
  {
    what: 'refused',
    result: { accepted: false, reason: 'Attempt 2 is active.' },
    says: 'Attempt 2 is active.',
    // What was refused did nothing, so the next try is another one.
    keys: ['implement-1', 'implement-3'],
  },
  // Omnigrex may have done what it did not answer, so the next try is the same one (UI-Q12).
  { what: 'lost', result: 'lost', says: 'Omnigrex did not answer.', keys: ['implement-1', 'implement-1'] },
] as const) {
  test(`what a person wrote stays when the panel goes while it is on its way and is ${what}`, async ({
    page,
    events,
  }) => {
    const arrive = Promise.withResolvers<void>();
    const list = (key: string, reason?: string): Schemas['ActionList'] => ({
      actions: [declared('implement', { input: 'optional', admissible: !reason, key, reason }), close],
    });
    await shows(page, { ...choice, list: list('implement-1') });
    const writes = await decides(page, 'W-3/actions/implement', async (write) => {
      if (write > 1) {
        return accepted;
      }
      await arrive.promise;
      return result;
    });
    await page.goto('/work-items/W-3');
    await expectPanel(page, 'Choose how to go on');
    await panel(page)
      .getByRole('button', { name: /add a note/i })
      .click();
    await panel(page)
      .getByRole('textbox', { name: /implement/ })
      .fill('Mind the commas.');
    await buttonOf(panel(page), 'implement').click();
    await expect.poll(() => writes.length).toBe(1);

    // Somebody else goes on with the work meanwhile.
    await expect.poll(events.open).toBe(1);
    await shows(page, { ...resumed, list: list('implement-2', 'a Stage runs.') });
    await events.changed('W-3');
    await expect(page.getByRole('heading', { level: 1 })).toContainText('Resumed');
    await expectNoPanel(page);
    arrive.resolve();
    await expect(page.getByRole('alert').filter({ hasText: says })).toBeVisible();
    const text = main(page).getByRole('textbox', { name: /implement/ });
    await expect(text).toHaveValue('Mind the commas.');
    await expectHindered(main(page).getByRole('button', { name: 'implement' }), 'a Stage runs.');

    // The work comes back to the person, who sends the same again.
    await shows(page, { ...choice, item: { state: 'idle', title: 'Idle again' }, list: list('implement-3') });
    await events.changed('W-3');
    await expectPanel(page, 'Choose how to go on');
    await expectDraft(panel(page), 'implement', 'Mind the commas.');
    await buttonOf(panel(page), 'implement').click();
    await expect.poll(() => writes.map(({ body }) => body)).toEqual(Array(2).fill({ text: 'Mind the commas.' }));
    expect(writes.map(({ key }) => key)).toEqual(keys);
  });
}
