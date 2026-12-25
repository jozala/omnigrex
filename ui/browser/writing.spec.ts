import { answer, decides, expect, type Schemas, test } from './api';

// What the forms of M9 slice U3 decide beside inbox.spec.ts and answering.spec.ts.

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

test('the way back to the inbox keeps its filter', async ({ page }) => {
  const entry = { work_item: farewell, needed: [round] };
  await answer(page, {
    inbox: [entry, { ...entry, work_item: { ...farewell, reference: 'W-4', title: 'Another' } }],
    involved: ['W-3'],
    ...pageWith(round),
  });
  await page.goto('/inbox');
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
