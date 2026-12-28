import { answer, decides, expect, type Schemas, test, withoutScrollAnchoring } from './api';
import { openText } from './forms';

// What the forms of M9 slice U3 decide beside answering.spec.ts.

const at = '2026-12-20T09:00:00Z';
const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const farewell: Schemas['WorkItem'] = {
  reference: 'W-3',
  title: 'Add a farewell',
  repository: 'acme/widgets',
  state: 'waiting_for_input',
};
const steered: Schemas['TimelineEntry'] = { kind: 'steering', at, author: ann, reference: 'A1', text: 'Be brief.' };
const round: Schemas['TimelineEntry'] = {
  kind: 'question_round',
  at,
  author: { kind: 'agent', name: 'developer' },
  reference: 'R1',
  open: true,
  questions: [{ id: 'q-tone', text: 'Which tone?', options: [{ id: 'warm', label: 'Warm' }] }],
};
const pageWith = (...timeline: Schemas['TimelineEntry'][]) => ({
  pages: [{ work_item: farewell, timeline, plan_revisions: [] }],
});

test('one form for a text is there at a time, and none loses what was begun', async ({ page }) => {
  await answer(page, pageWith(steered, round));
  await decides(page, 'W-3/amendments', async () => {
    const amended: Schemas['TimelineEntry'] = {
      ...steered,
      kind: 'amendment',
      reference: 'A2',
      target: 'A1',
      text: 'Be long.',
    };
    // It comes before the round in the timeline.
    await answer(page, pageWith(steered, amended, round));
    return { accepted: true, by: ann };
  });
  await page.goto('/work-items/W-3');
  const comment = page.getByRole('textbox', { name: 'Comment' });
  const tone = page.getByRole('group', { name: 'Which tone?' });
  await comment.fill('I began this.');
  await tone.getByRole('textbox').fill('And this.');
  await tone.getByRole('button', { name: 'Warm' }).click();

  await page.getByRole('button', { name: 'Amend A1' }).click();
  await expect(page.getByRole('textbox', { name: 'Amendment' })).toBeFocused();
  await expect(comment).toHaveCount(0);
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(comment).toHaveValue('I began this.');

  await page.getByRole('button', { name: 'Amend A1' }).click();
  await page.getByRole('textbox', { name: 'Amendment' }).fill('Be long.');
  await page.getByRole('button', { name: 'Send amendment' }).click();
  await expect(page.getByRole('article').filter({ hasText: 'Be long.' })).toBeVisible();
  await expect(comment).toHaveValue('I began this.');
  await expect(tone.getByRole('textbox')).toHaveValue('And this.');
  await expect(tone.getByRole('button', { pressed: true })).toHaveCount(1);
});

test('a choice can be taken back', async ({ page }) => {
  await answer(page, pageWith(round));
  const writes = await decides(page, 'W-3/answers', () => ({ accepted: true, by: ann }));
  await page.goto('/work-items/W-3');
  const tone = page.getByRole('group', { name: 'Which tone?' });
  await tone.getByRole('button', { name: 'Warm' }).click();
  await tone.getByRole('button', { name: 'Warm' }).click();
  await tone.getByRole('textbox').fill('Neither.');
  await page.getByRole('button', { name: 'Send answers' }).click();
  await expect
    .poll(() => writes.map(({ body }) => body))
    .toEqual([{ target: 'R1', answers: [{ question: 'q-tone', text: 'Neither.' }] }]);
  // The answers are with Omnigrex, also when the page cannot tell yet.
  await expect(page.getByRole('button', { name: 'Send answers' })).toBeDisabled();
});

test('the way back to Home keeps its filter', async ({ page }) => {
  const entry = { work_item: farewell, needed: [round] };
  await answer(page, {
    inbox: [entry, { ...entry, work_item: { ...farewell, reference: 'W-4', title: 'Another' } }],
    involved: ['W-3'],
    ...pageWith(round),
  });
  await page.goto('/');
  await page.getByRole('checkbox', { name: /involving me/i }).check();
  await page.getByRole('link', { name: 'Add a farewell' }).click();
  await expect(page.getByRole('group', { name: 'Which tone?' })).toBeVisible();
  await page.goBack();
  await expect(page.getByRole('link', { name: 'Add a farewell' })).toBeVisible();
  await expect(page.getByRole('checkbox', { name: /involving me/i })).toBeChecked();
  await expect(page.getByRole('link', { name: 'Another' })).toHaveCount(0);
});

test('what a person writes while a write is on its way stays', async ({ page }) => {
  const answered = { ...round, open: undefined };
  await answer(page, pageWith(steered, round));
  let arrive = () => {};
  const held = () => new Promise<void>((resolve) => (arrive = resolve));
  const decided = async () => {
    await held();
    await answer(page, pageWith(steered, answered));
    return { accepted: true, by: ann };
  };
  const comment = page.getByRole('textbox', { name: 'Comment' });
  const amendment = page.getByRole('textbox', { name: 'Amendment' });
  const tone = page.getByRole('group', { name: 'Which tone?' }).getByRole('textbox');
  for (const { path, field, name, opened } of [
    { path: 'comments', field: comment, name: 'Send comment' },
    { path: 'amendments', field: amendment, name: 'Send amendment', opened: 'Amend A1' },
    { path: 'answers', field: tone, name: 'Send answers' },
  ]) {
    const writes = await decides(page, `W-3/${path}`, decided);
    await answer(page, pageWith(steered, round));
    await page.goto('/work-items/W-3');
    if (opened) {
      await page.getByRole('button', { name: opened }).click();
    }
    await field.fill('Be warm.');
    await page.getByRole('button', { name }).click();
    await expect.poll(() => writes.length).toBe(1);
    await field.fill('Be warm. And brief.');
    arrive();
    await expect(page.getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' }).last()).toBeVisible();
    await expect(field, name).toHaveValue('Be warm. And brief.');
  }
});

test('answers that were not sent stay when the round is not open any more', async ({ page }) => {
  await answer(page, pageWith(round));
  await decides(page, 'W-3/comments', async () => {
    await answer(page, pageWith({ ...round, open: undefined }));
    return { accepted: true, by: ann };
  });
  await page.goto('/work-items/W-3');
  const tone = page.getByRole('group', { name: 'Which tone?' });
  await tone.getByRole('textbox').fill('Neither.');
  await page.getByRole('textbox', { name: 'Comment' }).fill('Wait for me.');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(page.getByText('This round does not wait for an answer any more.')).toBeVisible();
  await expect(tone.getByRole('textbox')).toHaveValue('Neither.');
  await tone.getByRole('textbox').fill('');
  await expect(tone).toHaveCount(0);
  await expect(page.getByRole('article')).toContainText('Which tone?');
});

test('a round that is over tells what became of the answers in the form', async ({ page }) => {
  await answer(page, pageWith(round));
  const writes = await decides(page, 'W-3/answers', async (write) => {
    // Somebody comments meanwhile, which reads the page again.
    await answer(page, pageWith({ ...round, open: undefined }));
    return write === 1 ? 'lost' : { accepted: true, by: ann, repeated: 'by_you' };
  });
  await decides(page, 'W-3/comments', () => ({ accepted: true, by: ann }));
  await page.goto('/work-items/W-3');
  const tone = page.getByRole('group', { name: 'Which tone?' });
  await tone.getByRole('textbox').fill('Neither.');
  await page.getByRole('button', { name: 'Send answers' }).click();
  await expect(page.getByText('Omnigrex did not answer.')).toBeVisible();
  await page.getByRole('textbox', { name: 'Comment' }).fill('Still there?');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(page.getByText('Omnigrex did not say whether it took this from you:')).toBeVisible();
  // What they write now was sent by nobody.
  await tone.getByRole('textbox').fill('Neither, please.');
  await expect(page.getByText('Omnigrex did not take this from you:')).toBeVisible();
  await tone.getByRole('textbox').fill('Neither.');
  await expect(page.getByText('Omnigrex did not say whether it took this from you:')).toBeVisible();
  await page.getByRole('button', { name: 'Send answers' }).click();
  await expect(tone).toHaveCount(0);
  expect(writes[1]?.key).toBe(writes[0]?.key);
});

test('an amendment is not replaced by another one, and blanks are not sent', async ({ page }) => {
  await answer(page, pageWith(steered, { ...steered, reference: 'A2' }));
  await page.goto('/work-items/W-3');
  await page.getByRole('button', { name: 'Amend A1' }).click();
  await expect(page.getByRole('button', { name: 'Amend A2' })).toHaveCount(0);
  const amendment = page.getByRole('textbox', { name: 'Amendment' });
  await amendment.fill('  ');
  // A request would fail the test, since nothing answers it.
  await page.getByRole('button', { name: 'Send amendment' }).click();
  await expect(amendment).toBeFocused();
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('button', { name: 'Amend A1' })).toBeFocused();
});

const inputs: Schemas['TimelineEntry'][] = [
  { kind: 'answer', at, author: ann, reference: 'A1', target: 'R1', text: 'Warm.' },
  { kind: 'amendment', at, author: ann, reference: 'A2', target: 'A1', text: 'Very warm.' },
  { ...steered, reference: 'A3' },
];

test('what Omnigrex would refuse is disabled or not there, with the reason', async ({ page }) => {
  const nobody = 'no Stage is running on this Work Item right now.';
  const ended = 'the work that this belongs to has ended.';
  await answer(page, {
    pages: [
      {
        work_item: farewell,
        timeline: inputs.map((entry) => (entry.reference === 'A1' ? { ...entry, amendment_refusal: ended } : entry)),
        plan_revisions: [],
        steering_refusal: nobody,
      },
    ],
  });
  await page.goto('/work-items/W-3');
  const instruction = page.getByRole('button', { name: 'Send instruction' });
  await expect(page.getByText(`No instruction now: ${nobody}`)).toBeVisible();
  await expect(instruction).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Send comment' })).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Amend A1' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Amend A1' })).toHaveAccessibleDescription(
    `No amendment now: ${ended}`,
  );
  // A person can amend each of their inputs, also an amendment.
  for (const reference of ['A2', 'A3']) {
    await page.getByRole('button', { name: `Amend ${reference}` }).click();
    await expect(page.getByRole('textbox', { name: `Amendment of ${reference}` })).toBeVisible();
    await page.getByRole('button', { name: 'Cancel' }).click();
  }
});

test('one reason for all amendments stands once', async ({ page }) => {
  const nobody = 'no work is active on the Work Item.';
  await answer(page, pageWith(...inputs.map((entry) => ({ ...entry, amendment_refusal: nobody }))));
  await page.goto('/work-items/W-3');
  for (const { reference } of inputs) {
    const button = page.getByRole('button', { name: `Amend ${reference}` });
    await expect(button).toBeDisabled();
    await expect(button).toHaveAccessibleDescription(`No amendment now: ${nobody}`);
  }
  await expect(page.getByText(nobody)).toHaveCount(1);
});

test('different reasons against amendments stay at their entries', async ({ page }) => {
  const ended = 'the work that this belongs to has ended.';
  const gone = 'the agent never runs again on the Work Item.';
  const reasons = [ended, ended, gone];
  await answer(page, pageWith(...inputs.map((entry, index) => ({ ...entry, amendment_refusal: reasons[index] }))));
  await page.goto('/work-items/W-3');
  for (const [index, { reference }] of inputs.entries()) {
    const button = page.getByRole('button', { name: `Amend ${reference}` });
    const reason = `No amendment now: ${reasons[index]}`;
    await expect(page.getByRole('article').filter({ has: button }).getByText(reason)).toBeVisible();
    await expect(button).toHaveAccessibleDescription(reason);
  }
  await expect(page.getByText('No amendment now:')).toHaveCount(3);
});

test('a refusal shows what is new and keeps the draft', async ({ page }) => {
  const reason = 'Newer questions replaced these. Answer those instead.';
  const replaced = { ...round, open: undefined };
  const next = { ...round, reference: 'R2', questions: [{ id: 'q-length', text: 'How long?' }] };
  const refusal = 'the work has ended.';
  const tone = page.getByRole('group', { name: 'Which tone?' }).getByRole('textbox');
  for (const { path, field, name, opened } of [
    { path: 'answers', field: tone, name: 'Send answers' },
    { path: 'steering', field: page.getByRole('textbox', { name: 'instruction' }), name: 'Send instruction' },
    {
      path: 'amendments',
      field: page.getByRole('textbox', { name: 'Amendment' }),
      name: 'Send amendment',
      opened: true,
    },
  ]) {
    await answer(page, pageWith(steered, round));
    await decides(page, `W-3/${path}`, async () => {
      await answer(page, {
        pages: [
          {
            work_item: farewell,
            timeline: [{ ...steered, amendment_refusal: refusal }, replaced, next],
            plan_revisions: [],
            steering_refusal: refusal,
          },
        ],
      });
      return { accepted: false, reason };
    });
    await page.goto('/work-items/W-3');
    if (opened) {
      await page.getByRole('button', { name: 'Amend A1' }).click();
    }
    await field.fill('Be warm.');
    await page.getByRole('button', { name }).click();
    await expect(page.getByRole('group', { name: 'How long?' }), name).toBeVisible();
    await expect(page.getByRole('alert')).toContainText(reason);
    await expect(field, name).toHaveValue('Be warm.');
    if (path === 'steering') {
      await expect(page.getByRole('button', { name })).toHaveCount(0);
      await expect(page.getByText(`No instruction now: ${refusal}`)).toBeVisible();
    } else if (path === 'amendments') {
      await expect(page.getByRole('button', { name })).toBeDisabled();
    }
  }
});

test('answers need at least one, and what is left out is named before', async ({ page }) => {
  const questions = [
    ...(round.questions ?? []),
    { id: 'q-length', text: 'How long?' },
    { id: 'q-file', text: 'Which file?' },
  ];
  await answer(page, pageWith({ ...round, questions }));
  await page.goto('/work-items/W-3');
  const send = page.getByRole('button', { name: 'Send answers' });
  await send.click();
  await expect(page.getByRole('alert')).toContainText('Answer at least one question.');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await page.getByRole('group', { name: 'How long?' }).getByRole('textbox').fill('Short.');
  await expect(page.getByRole('alert')).toHaveCount(0);
  await send.click();
  await expect(page.getByRole('dialog').getByRole('listitem')).toHaveText(['Which tone?', 'Which file?']);
});

test('the page says when the agent reads later what a person wrote', async ({ page }) => {
  await answer(page, pageWith(...inputs));
  await decides(page, 'W-3/amendments', () => ({ accepted: true, by: ann, delivered_later: true }));
  await decides(page, 'W-3/comments', () => ({ accepted: true, by: ann }));
  await page.goto('/work-items/W-3');
  const later = page.getByText('The agent that this is for does not run now.');
  await page.getByRole('textbox', { name: 'Comment' }).fill('Hello.');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Done, by Ann Nowak.' })).toBeVisible();
  await expect(later).toHaveCount(0);
  await page.getByRole('button', { name: 'Amend A1' }).click();
  await page.getByRole('textbox', { name: 'Amendment' }).fill('Cold.');
  await page.getByRole('button', { name: 'Send amendment' }).click();
  await expect(later).toBeVisible();
});

test('a text that was not taken stays, and tells whose was', async ({ page }) => {
  const carl: Schemas['Author'] = { kind: 'user', name: 'Carl Berg' };
  const comment = page.getByRole('textbox', { name: 'Comment' });
  const tone = page.getByRole('group', { name: 'Which tone?' }).getByRole('textbox');
  const amendment = page.getByRole('textbox', { name: 'Amendment' });
  for (const { path, field, name, opened } of [
    { path: 'comments', field: comment, name: 'Send comment' },
    { path: 'answers', field: tone, name: 'Send answers' },
    { path: 'amendments', field: amendment, name: 'Send amendment', opened: true },
  ]) {
    for (const { by, repeated, says } of [
      { by: ann, repeated: 'by_you', says: 'You did this before' },
      { by: carl, repeated: 'by_somebody_else', says: 'Carl Berg did this before you' },
    ] as const) {
      await answer(page, pageWith(steered, round));
      await decides(page, `W-3/${path}`, () => ({ accepted: true, by, repeated }));
      await page.goto('/work-items/W-3');
      if (opened) {
        await page.getByRole('button', { name: 'Amend A1' }).click();
      }
      await field.fill('Be warm.');
      await page.getByRole('button', { name }).click();
      await expect(page.getByRole('main')).toContainText(says);
      await expect(field, `${name}, ${repeated}`).toHaveValue('Be warm.');
    }
  }
});

test('two equal comments in a row are two writes', async ({ page }) => {
  await answer(page, pageWith(steered));
  const writes = await decides(page, 'W-3/comments', () => ({ accepted: true, by: ann }));
  await page.goto('/work-items/W-3');
  const comment = page.getByRole('textbox', { name: 'Comment' });
  for (const count of [1, 2]) {
    await comment.fill('Thank you.');
    await page.getByRole('button', { name: 'Send comment' }).click();
    await expect.poll(() => writes.length).toBe(count);
    await expect(comment).toHaveValue('');
  }
  expect(writes[0]?.key).not.toBe(writes[1]?.key);
});

test('a page that cannot be read again keeps what the person writes', async ({ page }) => {
  await answer(page, pageWith(steered, round));
  await decides(page, 'W-3/comments', async () => {
    await page.route('**/api/work-items/W-3', (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));
    return { accepted: true, by: ann };
  });
  await page.goto('/work-items/W-3');
  const tone = page.getByRole('group', { name: 'Which tone?' }).getByRole('textbox');
  await tone.fill('Be warm.');
  await page.getByRole('textbox', { name: 'Comment' }).fill('Hello.');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(page.getByText('The page may be out of date')).toBeVisible();
  await expect(tone).toHaveValue('Be warm.');
});

test('a Home that cannot read the inbox does not look empty, and an entry leads to its answer', async ({ page }) => {
  await answer(page, {});
  await page.route('**/api/inbox*', (route) => route.fulfill({ status: 500, json: { error: 'It failed.' } }));
  await page.goto('/');
  await expect(page.getByText('What needs you could not be loaded')).toBeVisible();
  await expect(page.getByText('Nothing needs you now.')).toHaveCount(0);
  await answer(page, { inbox: [{ work_item: farewell, needed: [round] }] });
  await page.goto('/');
  await expect(page.getByRole('link', { name: 'Add a farewell' })).toHaveAttribute('href', '/work-items/W-3#actions');
});

test('a link to a round leads there at once, and nobody is disturbed who answers while the actions load', async ({
  page,
}) => {
  await answer(page, pageWith(...Array.from({ length: 30 }, () => ({ ...steered, reference: undefined })), round));
  let load = () => {};
  const loading = new Promise<void>((resolve) => {
    load = resolve;
  });
  await page.route('**/api/work-items/W-3/actions', async (route) => {
    await loading;
    await route.fallback();
  });
  await page.goto('/work-items/W-3#R1');
  await expect(page.getByRole('article').filter({ hasText: 'Which tone?' })).toBeInViewport();
  const tone = page.getByRole('group', { name: 'Which tone?' }).getByRole('textbox');
  await tone.pressSequentially('Be ');
  load();
  await expect(page.getByText('Loading what you can do…')).toHaveCount(0);
  await expect(tone).toBeFocused();
  await page.keyboard.type('warm.');
  await expect(tone).toHaveValue('Be warm.');
});

test('nobody is disturbed who chose an option or scrolled while the actions load', async ({ page }) => {
  // With entries after the round, the page does not end there, so its length does not scroll it.
  const others = Array.from({ length: 30 }, () => ({ ...steered, reference: undefined }));
  await answer(page, pageWith(...others, round, ...others));
  let load = () => {};
  await page.route('**/api/work-items/W-3/actions', async (route) => {
    await new Promise<void>((resolve) => {
      load = resolve;
    });
    await route.fallback();
  });
  const loading = page.getByText('Loading what you can do…');
  const warm = page.getByRole('group', { name: 'Which tone?' }).getByRole('button', { name: 'Warm' });
  await withoutScrollAnchoring(page);
  await page.goto('/work-items/W-3#R1');
  await warm.click();
  await expect(warm).toBeFocused();
  load();
  await expect(loading).toHaveCount(0);
  await expect(warm).toBeFocused();
  await expect(warm).toHaveAttribute('aria-pressed', 'true');

  await page.reload();
  await expect(page.getByRole('article').filter({ hasText: 'Which tone?' })).toBeInViewport();
  await page.evaluate(() => window.scrollTo(0, 0));
  load();
  await expect(loading).toHaveCount(0);
  await expect(page.getByRole('heading', { level: 1 })).toBeInViewport();
});

test('what a person wrote to agents stays when they move the Work Item, and the other way around', async ({ page }) => {
  const polish: Schemas['Action'] = {
    kind: 'declared',
    name: 'polish',
    input: 'optional',
    admissible: true,
    key: 'polish-1',
  };
  const close: Schemas['Action'] = { kind: 'close', admissible: true, key: 'close:0' };
  const actions = { 'W-3': { actions: [polish, close] } };
  await answer(page, { ...pageWith(steered, round), actions });
  await decides(page, 'W-3/comments', () => ({ accepted: true, by: ann }));
  await decides(page, 'W-3/close', async () => {
    const refusal = 'the work has ended.';
    const timeline = [
      { ...steered, amendment_refusal: refusal },
      { ...round, open: undefined },
    ];
    await answer(page, {
      pages: [{ work_item: { ...farewell, state: 'closed' }, timeline, plan_revisions: [], steering_refusal: refusal }],
      actions: { 'W-3': { actions: [{ ...polish, admissible: false, reason: 'W-3 is closed.', key: 'polish-2' }] } },
    });
    return { accepted: true, by: ann };
  });
  await page.goto('/work-items/W-3');
  const wish = await openText(page, 'polish');
  const tone = page.getByRole('group', { name: 'Which tone?' }).getByRole('textbox');
  const comment = page.getByRole('textbox', { name: 'Comment' });
  await wish.fill('Mention the licence.');
  await tone.fill('Be warm.');
  await comment.fill('Hello.');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(comment).toHaveValue('');
  await expect(wish).toHaveValue('Mention the licence.');

  await comment.fill('Is it over?');
  await page.getByRole('button', { name: 'Close' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Close Work Item', exact: true }).click();
  await expect(page.getByRole('button', { name: 'polish' })).toBeDisabled();
  await expect(page.getByText('This round does not wait for an answer any more.')).toBeVisible();
  await expect(tone).toHaveValue('Be warm.');
  await expect(comment).toHaveValue('Is it over?');
  await expect(wish).toHaveValue('Mention the licence.');
  await expect(page.getByRole('button', { name: 'Send instruction' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Send comment' })).toBeEnabled();
});
