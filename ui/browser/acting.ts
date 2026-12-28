import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas } from './api';
import { contrasts } from './contrast';
import { minute, omnigrex, pageOf } from './reading';

// What the tests of acting on a Work Item share: its actions, and where a person finds what they can do.

export type Action = Schemas['Action'];

export const site = 'https://code.example/acme/widgets';
export const proposal: Schemas['ChangeProposal'] = { name: 'Pull Request #382', url: `${site}/pull/382` };
export const commit = '0b5e7c1d2f3a4b5c6d7e8f9a0b1c2d3e4f5a6b7c';
export const accepted: Schemas['ActionResult'] = { accepted: true, by: { kind: 'user', name: 'Ann Nowak' } };

/** An action that the Workflow declares, which takes no text and is possible unless more says otherwise. */
export const declared = (name: string, more: Partial<Action> = {}): Action => ({
  kind: 'declared',
  name,
  description: `This is what ${name} does.`,
  input: 'none',
  admissible: true,
  key: `${name}-1`,
  ...more,
});
export const resume: Action = { kind: 'resume', admissible: true, stage: 'drafting', key: 'resume-1' };
export const noResume: Action = { kind: 'resume', admissible: false, reason: 'the work is active.', key: 'resume-2' };
export const close: Action = { kind: 'close', admissible: true, key: 'close-1' };
export const reopen: Action = { kind: 'reopen', admissible: true, key: 'reopen-1' };

export const handoff = (at: number, cause: string, text?: string): Schemas['TimelineEntry'] => ({
  kind: 'human_handoff',
  at: minute(at),
  author: omnigrex,
  attempt: 1,
  cause,
  text,
});

/** The Work Item W-3 as the API tells it. */
export type Shown = {
  item: Partial<Schemas['WorkItem']>;
  timeline?: Schemas['TimelineEntry'][];
  more?: Partial<Schemas['WorkItemPage']>;
  list?: Schemas['ActionList'] | { unreachable: string };
  starts?: Schemas['WorkflowStart'][];
};

/** Answers with W-3 from now on. A page that is open learns of it only from the event stream or after a write. */
export const shows = (page: Page, { item, timeline, more, list = { actions: [close] }, starts = [] }: Shown) =>
  answer(page, { pages: [pageOf(item, timeline, more)], actions: { 'W-3': list }, starts: { 'W-3': starts } });

export const main = (page: Page) => page.getByRole('main');
/** The side column with the facts of the Work Item, which slice D4 calls "Details". */
export const column = (page: Page) => main(page).getByRole('complementary', { name: 'Details' });
/** What a person can do has this address, wherever it stands (redesign plan, section 5.1). */
const addressed = (page: Page) => page.locator('#actions');

/** The panel "Needs you": the region at the address `#actions`, or around the heading that has the address. */
export const panel = (page: Page) =>
  main(page)
    .getByRole('region')
    .filter({ has: addressed(page) })
    .or(main(page).getByRole('region').and(addressed(page)))
    .first();

/** The beginnings of the headings that ask a person to do something. */
const asking = /needs you|^(answer|choose|merge|resume|take over|close)\b/i;

/** Checks that the panel "Needs you" is there, and not in the side column, with a heading that says what to do. */
export async function expectPanel(page: Page, heading: string | RegExp): Promise<void> {
  await expect(
    panel(page).getByRole('heading', { name: heading, exact: true }),
    'the heading of the panel "Needs you"',
  ).toBeVisible();
  await expect(column(page).locator('#actions'), 'the panel in the side column').toHaveCount(0);
}

/** Checks that nothing asks a person to act, and that the address `#actions` names the actions in the side column. */
export async function expectNoPanel(page: Page): Promise<void> {
  await expect(column(page).locator('#actions'), 'the actions in the side column').toHaveCount(1);
  await expect(main(page).getByRole('heading', { name: asking }), 'the headings that ask to act').toHaveCount(0);
}

/** The button that runs the action called name, or opens its field. */
export const buttonOf = (within: Locator, name: string) => within.getByRole('button', { name, exact: true });
/** The text field of an action has the name of the action in its own, so that who hears the page can tell them apart. */
export const fieldOf = (within: Locator, name: string) => within.getByRole('textbox', { name: new RegExp(name, 'i') });
/** The note of a resume. */
export const noteOf = (within: Locator) => within.getByRole('textbox', { name: /note/i });
/** What sends the text of an action whose field is open. The button that opened the field may still stand before it. */
export const sendOf = (within: Locator, name: string) =>
  within.getByRole('button', { name: new RegExp(`\\b${name}\\b|^send`, 'i') }).last();

/** Checks that what a person wrote for an action is still there. They may have to open the field again. */
export async function expectDraft(within: Locator, name: string, text: string): Promise<void> {
  const field = fieldOf(within, name);
  await expect(async () => {
    if (!(await field.isVisible())) {
      await buttonOf(within, name).click({ timeout: 500 });
    }
    await expect(field).toHaveValue(text, { timeout: 500 });
  }).toPass({ timeout: 10_000 });
}

/** Checks that a person sees the reason why a control is disabled, and that a screen reader says it with the control. */
export async function expectHindered(control: Locator, reason: string): Promise<void> {
  await expect(control).toBeDisabled();
  await expect(control).toHaveAccessibleDescription(new RegExp(reason.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
  await expect(control.page().getByText(reason).filter({ visible: true })).not.toHaveCount(0);
}

/** A text to look for among those that contrasts returns, of which an element may hold several parts beside each other. */
export const withoutSpaces = (text: string) => text.replace(/\s/g, '');

/** The names of the buttons and links in within that are filled, so that they stand out from the page. */
export async function filledIn(within: Locator): Promise<string[]> {
  const names = await within.getByRole('button').or(within.getByRole('link')).allInnerTexts();
  const { texts, behind: around } = await contrasts(within.page(), 'button, button *, a, a *');
  const filled = texts
    .filter(({ behind }) => (Math.max(behind, around) + 0.05) / (Math.min(behind, around) + 0.05) >= 3)
    .map(({ text }) => withoutSpaces(text));
  return names.filter((name) => filled.some((text) => withoutSpaces(name).includes(text)));
}
