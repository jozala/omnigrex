import type { Locator, Page } from '@playwright/test';
import { answer, expect, type Schemas, test } from './api';

// M9 slice U5, starting work (UI-Q4, Q5, Q12, Q15, Q16, Q28, Q29, Q38, Q41, Q42; M9 plan sections 2.4 and 4.1).
// The scenarios of internal/scenario/configurabletarget cover what the API decides.
// The provider supplies the word for what mirrors a Work Item. Here it is a Ticket, which the page cannot know.

const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const carl: Schemas['Author'] = { kind: 'user', name: 'Carl Berg' };
const accepted = (by = ann): Schemas['ActionResult'] => ({ accepted: true, by });
const refused = (reason: string): Schemas['ActionResult'] => ({ accepted: false, reason });

const installed: Schemas['RepositoryList'] = { repositories: [{ name: 'acme/gadgets' }, { name: 'acme/widgets' }] };
const mirrored: Schemas['RepositoryList'] = { ...installed, mirror_kind: 'Ticket' };
const workflows = { 'acme/gadgets': ['audit'], 'acme/widgets': ['delivery', 'planning'] };

/** The page of W-5, on which nobody started a Workflow, with changes. */
const greeting = (changes: Partial<Schemas['WorkItemPage']> = {}): Schemas['WorkItemPage'] => ({
  work_item: { reference: 'W-5', title: 'Add a greeting', repository: 'acme/widgets', state: 'not_started' },
  description: 'Greet new contributors.',
  timeline: [],
  plan_revisions: [],
  ...changes,
});

const offered: Schemas['WorkflowStart'][] = [
  { name: 'delivery', admissible: true, key: 'start:delivery' },
  { name: 'planning', admissible: true, key: 'start:planning' },
];

const choice = (page: Page, name: string) => page.getByRole('combobox', { name, exact: true });
const field = (page: Page, name: string) => page.getByRole('textbox', { name, exact: true });

/** Clicks what must be there, so that a test without it fails at once and says what is missing. */
async function click(control: Locator): Promise<void> {
  await expect(control).toBeVisible();
  await control.click();
}

/** Opens the form as a person does. */
async function openForm(page: Page): Promise<void> {
  await page.goto('/');
  await click(page.getByRole('link', { name: 'New Work Item', exact: true }));
  await expect(page).toHaveURL('/work-items/new');
}

/** Opens the form, and fills in a title and a description for acme/widgets. */
async function describeWork(page: Page): Promise<void> {
  await openForm(page);
  await choice(page, 'Repository').selectOption('acme/widgets');
  await field(page, 'Title').fill('Add a greeting');
  await field(page, 'Description').fill('Greet new contributors.');
}

const createWorkItem = (page: Page) => page.getByRole('button', { name: 'Create Work Item' });

test('work-item-started-without-issue', async ({ page }) => {
  const writes = await answer(page, {
    repositories: installed,
    workflows,
    pages: [greeting()],
    writes: { '/api/work-items': () => ({ ...accepted(), reference: 'W-5', start: accepted() }) },
  });
  await openForm(page);
  await expect(page.getByRole('heading', { name: 'New Work Item', level: 1 })).toBeVisible();
  await expect(page).toHaveTitle('New Work Item - Omnigrex');

  // The Workflows are those of the chosen repository.
  const workflow = choice(page, 'Workflow');
  await choice(page, 'Repository').selectOption('acme/gadgets');
  await expect(workflow.getByRole('option', { name: 'audit' })).toHaveCount(1);
  await expect(workflow.getByRole('option', { name: 'delivery' })).toHaveCount(0);
  await choice(page, 'Repository').selectOption('acme/widgets');
  await field(page, 'Title').fill('Add a greeting');
  await field(page, 'Description').fill('Greet new contributors.');
  await workflow.selectOption('delivery');
  await expect(workflow.getByRole('option', { name: 'audit' })).toHaveCount(0);
  await expect(page.getByRole('checkbox')).toHaveCount(0);
  await createWorkItem(page).click();

  await expect(page).toHaveURL('/work-items/W-5');
  await expect(page.getByRole('heading', { name: 'Add a greeting', level: 1 })).toBeVisible();
  expect(writes).toHaveLength(1);
  expect(writes[0]?.key).toBeTruthy();
  expect(writes[0]?.body).toMatchObject({
    repository: 'acme/widgets',
    title: 'Add a greeting',
    description: 'Greet new contributors.',
    workflow: 'delivery',
  });
});

test('ui-born-work-item-gets-issue, at creation and without a Workflow', async ({ page }) => {
  const writes = await answer(page, {
    repositories: mirrored,
    workflows,
    pages: [greeting({ mirror: { kind: 'Ticket', pending: true } })],
    writes: { '/api/work-items': () => ({ ...accepted(), reference: 'W-5', mirror: accepted() }) },
  });
  await describeWork(page);
  await page.getByRole('checkbox', { name: /Ticket/ }).check();
  await createWorkItem(page).click();

  await expect(page).toHaveURL('/work-items/W-5');
  await expect(page.getByText(/Ticket.*being created/i)).toBeVisible();
  await expect(page.getByRole('button', { name: /Create.*Ticket/i })).toHaveCount(0);
  expect(writes.map(({ body }) => body)).toEqual([expect.objectContaining({ mirror: true })]);
  expect(writes[0]?.body).not.toHaveProperty('workflow');
});

test('a person learns what of a creation did not happen', async ({ page }) => {
  const writes = await answer(page, {
    repositories: mirrored,
    workflows,
    pages: [greeting({ mirror: { kind: 'Ticket', key: 'mirror:0' } })],
    writes: {
      '/api/work-items': () => ({
        ...accepted(),
        reference: 'W-5',
        start: refused('The code host cannot be reached.'),
        mirror: refused('No Ticket can be created now.'),
      }),
    },
  });
  await describeWork(page);
  await choice(page, 'Workflow').selectOption('delivery');
  await page.getByRole('checkbox', { name: /Ticket/ }).check();
  await createWorkItem(page).click();

  await expect(page.getByText('The code host cannot be reached.')).toBeVisible();
  await expect(page.getByText('No Ticket can be created now.')).toBeVisible();
  await expect(page.getByRole('main')).toContainText('W-5');
  await expect(createWorkItem(page)).toHaveCount(0);
  expect(writes).toHaveLength(1);
});

test('a creation that failed keeps what the person wrote, and its repetition the key', async ({ page }) => {
  let answers = 0;
  const writes = await answer(page, {
    repositories: installed,
    workflows,
    pages: [greeting()],
    writes: {
      '/api/work-items': () => {
        answers += 1;
        return answers === 1 ? { error: 'Omnigrex could not do it. Try again.' } : { ...accepted(), reference: 'W-5' };
      },
    },
  });
  await describeWork(page);
  await createWorkItem(page).click();
  await expect(page.getByRole('alert')).toContainText('Omnigrex could not do it. Try again.');
  await expect(field(page, 'Title')).toHaveValue('Add a greeting');
  await expect(field(page, 'Description')).toHaveValue('Greet new contributors.');

  await createWorkItem(page).click();
  await expect(page).toHaveURL('/work-items/W-5');
  expect(writes).toHaveLength(2);
  expect(writes[1]?.key).toBe(writes[0]?.key);
});

test('a refused creation tells the reason and keeps what the person wrote', async ({ page }) => {
  await answer(page, {
    repositories: installed,
    workflows,
    writes: { '/api/work-items': () => refused('acme/widgets is not installed any more.') },
  });
  await describeWork(page);
  await createWorkItem(page).click();
  await expect(page.getByRole('alert')).toContainText('acme/widgets is not installed any more.');
  await expect(field(page, 'Description')).toHaveValue('Greet new contributors.');
});

test('work-item-created-not-started is started from its page', async ({ page }) => {
  const pages = [greeting()];
  const starts = { 'W-5': offered };
  const writes = await answer(page, {
    pages,
    starts,
    writes: {
      '/api/work-items/W-5/start': () => {
        pages[0] = greeting({
          work_item: { ...greeting().work_item, workflow: 'planning', state: 'running', active_stage: 'plan' },
        });
        const reason = 'The Attempt of planning is active.';
        starts['W-5'] = offered.map((start) => ({ ...start, admissible: false, reason }));
        return accepted(carl);
      },
    },
  });
  await page.goto('/work-items/W-5');
  await expect(choice(page, 'Workflow')).toBeVisible();
  await choice(page, 'Workflow').selectOption('planning');
  const start = page.getByRole('button', { name: 'Start', exact: true });
  await start.click();

  // Carl was faster, and the page now tells what the Work Item does.
  await expect(page.getByText(/Carl Berg/)).toBeVisible();
  await expect(page.getByRole('main')).toContainText('Running');
  // None can start while that one goes on, so there is nothing to choose.
  await expect(start).toHaveCount(0);
  await expect(choice(page, 'Workflow')).toHaveCount(0);
  expect(writes).toEqual([
    { path: '/api/work-items/W-5/start', key: 'start:planning', body: { workflow: 'planning' } },
  ]);
});

test('a refused start tells the reason', async ({ page }) => {
  await answer(page, {
    pages: [greeting()],
    starts: { 'W-5': offered },
    writes: { '/api/work-items/W-5/start': () => refused('W-5 is closed; reopen it first.') },
  });
  await page.goto('/work-items/W-5');
  await expect(choice(page, 'Workflow')).toBeVisible();
  await choice(page, 'Workflow').selectOption('delivery');
  await page.getByRole('button', { name: 'Start', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('W-5 is closed; reopen it first.');
});

test('the page can be read while the Workflows cannot', async ({ page }) => {
  await answer(page, {
    pages: [greeting()],
    starts: { 'W-5': { error: 'The code host cannot be reached now.' } },
  });
  await page.goto('/work-items/W-5');
  await expect(page.getByText('The code host cannot be reached now.')).toBeVisible();
  await expect(page.getByText('Greet new contributors.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
});

test('the title and the description are edited on the page', async ({ page }) => {
  const pages = [greeting()];
  let refusals = 1;
  const writes = await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/texts': ({ body }) => {
        if (refusals > 0) {
          refusals -= 1;
          return refused('a title has 1 to 256 characters on one line.');
        }
        const { title, description } = body as Schemas['WorkItemTexts'];
        pages[0] = greeting({ work_item: { ...greeting().work_item, title }, description });
        return accepted();
      },
    },
  });
  await page.goto('/work-items/W-5');
  await click(page.getByRole('button', { name: 'Edit' }));
  await expect(field(page, 'Title')).toHaveValue('Add a greeting');
  await expect(field(page, 'Description')).toHaveValue('Greet new contributors.');
  await field(page, 'Title').fill('Say hello');
  await field(page, 'Description').fill('Say it in *Polish*.');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alert')).toContainText('a title has 1 to 256 characters on one line.');
  await expect(field(page, 'Description')).toHaveValue('Say it in *Polish*.');

  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('heading', { name: 'Say hello', level: 1 })).toBeVisible();
  await expect(page.getByText('Say it in Polish.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Save' })).toHaveCount(0);
  expect(writes.at(-1)?.body).toEqual({ title: 'Say hello', description: 'Say it in *Polish*.' });
  // Work Items are not mirrored here, so the page offers nothing of the kind.
  await expect(page.getByRole('button', { name: /mirror|link|issue|ticket/i })).toHaveCount(0);
});

test('ui-born-work-item-gets-issue, later', async ({ page }) => {
  const pages = [greeting({ mirror: { kind: 'Ticket', key: 'mirror:0' } })];
  const writes = await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/mirror': () => {
        pages[0] = greeting({ mirror: { kind: 'Ticket', pending: true } });
        return accepted();
      },
    },
  });
  await page.goto('/work-items/W-5');
  await click(page.getByRole('button', { name: /Create.*Ticket/i }));
  await expect(page.getByText(/Ticket.*being created/i)).toBeVisible();
  expect(writes).toHaveLength(1);
  expect(writes[0]?.key).toBeTruthy();
});

test('ui-born-work-item-gets-issue, an existing one', async ({ page }) => {
  const pages = [greeting({ mirror: { kind: 'Ticket', key: 'mirror:0' } })];
  const url = 'https://code.example/acme/widgets/tickets/12';
  const writes = await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/mirror/link': ({ body }) => {
        if ((body as Schemas['ExistingMirror']).number !== 12) {
          return refused('Ticket #7 belongs to another Work Item.');
        }
        pages[0] = greeting({ mirror: { kind: 'Ticket', name: 'Ticket #12', url } });
        return accepted();
      },
    },
  });
  await page.goto('/work-items/W-5');
  const number = page.getByLabel(/Ticket number/i);
  const link = page.getByRole('button', { name: /^Link/ });
  await expect(number).toBeVisible();
  await number.fill('7');
  await link.click();
  await expect(page.getByRole('alert')).toContainText('Ticket #7 belongs to another Work Item.');
  await expect(number, 'what the person wrote is still there').toHaveValue('7');
  await number.fill('12');
  await link.click();

  const linked = page.getByRole('link', { name: 'Ticket #12' });
  await expect(linked).toHaveAttribute('href', url);
  await expect(linked).toHaveAttribute('rel', 'noopener noreferrer');
  await expect(number).toHaveCount(0);
  await expect(page.getByRole('button', { name: /Create.*Ticket/i })).toHaveCount(0);
  expect(writes.map(({ body }) => body)).toEqual([{ number: 7 }, { number: 12 }]);
  // A refusal changes nothing, so the page still gives the same key.
  expect(writes.map(({ key }) => key)).toEqual(['mirror:0', 'mirror:0']);
});

test('a failure to mirror tells which part it concerns and what to do', async ({ page }) => {
  const failure = { failed_at: '2026-12-20T09:00:00Z', reason: 'It refused the write.' };
  const mirror = { kind: 'Ticket', name: 'Ticket #12', url: 'https://code.example/acme/widgets/tickets/12' };
  await answer(page, {
    pages: [
      greeting({
        mirror,
        mirror_failures: [
          { ...failure, part: 'conversation', advice: 'Let the app write comments.' },
          { ...failure, part: 'work_item', advice: 'Let the app write tickets.' },
        ],
      }),
    ],
  });
  await page.goto('/work-items/W-5');
  const told = page.getByRole('alert');
  await expect(told.filter({ hasText: /conversation/i })).toContainText('Let the app write comments.');
  await expect(told.filter({ hasText: /title/i })).toContainText('Let the app write tickets.');
  await expect(told.filter({ hasText: 'It refused the write.' })).not.toHaveCount(0);
  await expect(page.getByRole('link', { name: 'Ticket #12' })).toBeVisible();
});
