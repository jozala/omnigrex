import type { Page } from '@playwright/test';
import { answer, expect, type Schemas, test, withoutScrollAnchoring } from './api';
import { contrasts } from './contrast';
import { lookOf } from './look';

// What a person meets on the way to starting work when something is missing (M9 slice U5).

const ann: Schemas['Author'] = { kind: 'user', name: 'Ann Nowak' };
const greeting: Schemas['WorkItemPage'] = {
  work_item: { reference: 'W-5', title: 'Add a greeting', repository: 'acme/widgets', state: 'not_started' },
  description: 'Greet new contributors.',
  timeline: [],
  plan_revisions: [],
};

test('a Work Item can be created while the Workflows cannot be read, and another repository has its own', async ({
  page,
}) => {
  const writes = await answer(page, {
    repositories: { repositories: [{ name: 'acme/gadgets' }, { name: 'acme/widgets' }] },
    workflows: { 'acme/widgets': ['delivery'] },
    pages: [greeting],
    writes: { '/api/work-items': () => ({ accepted: true, by: ann, reference: 'W-5' }) },
  });
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/gadgets');
  await expect(page.getByRole('alert')).toContainText('There is no such repository.');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  // A double click creates one.
  await page.getByRole('button', { name: 'Create Work Item' }).dblclick();
  await expect(page).toHaveURL('/work-items/W-5');
  expect(writes.map(({ body }) => body)).toEqual([
    { repository: 'acme/gadgets', title: 'Add a greeting', description: '' },
  ]);
});

test('without a repository nothing can be created', async ({ page }) => {
  await answer(page, {});
  await page.goto('/work-items/new');
  await expect(page.getByText('Omnigrex is not installed on any repository yet.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create Work Item' })).toHaveCount(0);
});

test('repositories that Omnigrex could not list yet are not none', async ({ page }) => {
  const repositories: Schemas['RepositoryList'] = { repositories: [], unknown: true };
  await answer(page, { repositories });
  await page.goto('/work-items/new');
  await expect(page.getByRole('alert')).toContainText('The repositories are not known yet');
  await expect(page.getByText('Omnigrex is not installed on any repository yet.')).toHaveCount(0);
  delete repositories.unknown;
  repositories.repositories.push({ name: 'acme/widgets' });
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('combobox', { name: 'Repository' })).toContainText('acme/widgets');
});

test('Workflows that Omnigrex cannot run are not offered, and the reason shows', async ({ page }) => {
  await answer(page, { repositories: { repositories: [{ name: 'acme/widgets' }] }, pages: [greeting] });
  const unreadable = 'delivery.yaml has no stages.';
  await page.route(/\/workflows(\?.*)?$/, (route) => route.fulfill({ json: { workflows: [], unreadable } }));
  await page.goto('/work-items/W-5');
  await expect(page.getByText(unreadable)).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await expect(page.getByText(unreadable)).toBeVisible();
});

test('an edit that is cancelled or changes nothing sends nothing', async ({ page }) => {
  const writes = await answer(page, { pages: [greeting] });
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  await page.getByRole('textbox', { name: 'Title' }).fill('Say hello');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await page.getByRole('button', { name: 'Edit' }).click();
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Greet new contributors.')).toBeVisible();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Add a greeting');
  expect(writes).toEqual([]);
});

/** Holds the answer to the writes to path until the test lets go. */
async function hold(page: Page, path: string): Promise<() => void> {
  let letGo = () => {};
  const held = new Promise<void>((resolve) => {
    letGo = resolve;
  });
  await page.route(`**${path}`, async (route) => {
    await held;
    await route.fallback();
  });
  return letGo;
}

test('what is changed while an edit is on its way stays to be saved', async ({ page }) => {
  const texts = { title: 'Add a greeting', description: 'Greet new contributors.' };
  const pages = [greeting];
  const writes = await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/texts': ({ body }) => {
        const { title, description } = Object.assign(texts, body);
        pages[0] = { ...greeting, work_item: { ...greeting.work_item, title }, description };
        return { accepted: true, by: ann };
      },
    },
  });
  const letGo = await hold(page, '/api/work-items/W-5/texts');
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  const description = page.getByRole('textbox', { name: 'Description' });
  await page.getByRole('textbox', { name: 'Title' }).fill('Say hello');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByText('Sending')).toBeVisible();
  await description.fill('Say it in Polish.');
  letGo();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Say hello');
  await expect(description).toHaveValue('Say it in Polish.');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(description).toHaveCount(0);
  await expect(page.getByText('Say it in Polish.')).toBeVisible();
  // Each says only what the person changed, so it takes back nothing that somebody else changed meanwhile.
  expect(writes.map(({ body }) => body)).toEqual([{ title: 'Say hello' }, { description: 'Say it in Polish.' }]);
});

test('a creation that is on its way cannot be changed, and can again when it failed', async ({ page }) => {
  await answer(page, {
    repositories: { repositories: [{ name: 'acme/widgets' }] },
    workflows: { 'acme/widgets': ['delivery'] },
    writes: { '/api/work-items': () => ({ error: 'Omnigrex could not do this. Try again.' }) },
  });
  const letGo = await hold(page, '/api/work-items');
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  const title = page.getByRole('textbox', { name: 'Title' });
  await title.fill('   ');
  await page.getByRole('button', { name: 'Create Work Item' }).click();
  await expect(page.getByText('Sending')).toHaveCount(0);
  await title.fill('Add a greeting');
  await title.press('Enter');
  await expect(page.getByText('Sending')).toBeVisible();
  await expect(title).not.toBeEditable();
  await expect(page.getByRole('textbox', { name: 'Description' })).not.toBeEditable();
  await expect(page.getByRole('combobox', { name: 'Workflow' })).toBeDisabled();
  letGo();
  await expect(page.getByRole('alert')).toContainText('Omnigrex could not do this.');
  await expect(page.getByText('The Work Item may have been created all the same.')).toBeVisible();
  await title.fill('Add a greeting in Polish');
  await expect(title).toHaveValue('Add a greeting in Polish');
});

test('what cannot be chosen while a creation is on its way looks like that, and can be read', async ({ page }) => {
  await answer(page, {
    repositories: { repositories: [{ name: 'acme/widgets' }], mirror_kind: 'Ticket' },
    workflows: { 'acme/widgets': ['delivery'] },
    writes: { '/api/work-items': () => ({ error: 'Omnigrex could not do this. Try again.' }) },
  });
  const letGo = await hold(page, '/api/work-items');
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  const select = page.getByRole('combobox', { name: 'Workflow' });
  const box = page.getByRole('checkbox', { name: 'Create a new Ticket for it' });
  const label = page.locator('label').filter({ has: box });
  const look = async () => {
    const [selected, labelled] = [await lookOf(select), await lookOf(label)];
    return { surface: selected.background, text: selected.colour, label: labelled.colour };
  };
  const looks = [];
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme });
    looks.push({ colorScheme, before: await look() });
  }
  await page.getByRole('button', { name: 'Create Work Item' }).click();
  await expect(select).toBeDisabled();
  await expect(box).toBeDisabled();
  await expect(select).toHaveCSS('cursor', 'not-allowed');
  await expect(label).toHaveCSS('cursor', 'not-allowed');
  for (const { colorScheme, before } of looks) {
    await page.emulateMedia({ colorScheme });
    await page.mouse.move(0, 0);
    const now = await look();
    for (const part of ['surface', 'text', 'label'] as const) {
      expect(now[part], `${part}, ${colorScheme}`).not.toBe(before[part]);
    }
    await select.hover({ force: true });
    expect(await look(), `with the pointer over it, ${colorScheme}`).toEqual(now);
    const { texts } = await contrasts(page, 'form select, form label');
    expect(texts.filter(({ contrast }) => contrast < 4.5)).toEqual([]);
  }
  letGo();
});

test('a Work Item that may have been created is in one of the lists to look at, whether it was started or not', async ({
  page,
}) => {
  const workItems = [greeting.work_item];
  await answer(page, {
    workItems,
    repositories: { repositories: [{ name: 'acme/widgets' }] },
    workflows: { 'acme/widgets': ['delivery'] },
    writes: { '/api/work-items': () => ({ error: 'Omnigrex could not do this. Try again.' }) },
  });
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('button', { name: 'Create Work Item' }).click();
  const list = (name: string) => page.getByRole('link', { name, exact: true }).getAttribute('href');
  const [notStarted, active] = [await list('not started'), await list('active ones')];
  await page.goto(notStarted ?? '');
  await expect(page.getByRole('link', { name: 'Add a greeting' })).toBeVisible();
  workItems[0] = { ...greeting.work_item, state: 'running', workflow: 'delivery' };
  await page.goto(active ?? '');
  await expect(page.getByRole('link', { name: 'Add a greeting' })).toBeVisible();
});

test('an edit that is taken back after its answer was lost is saved', async ({ page }) => {
  const pages = [greeting];
  let lost = true;
  const writes = await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/texts': ({ body }) => {
        const { title = greeting.work_item.title } = body as Schemas['WorkItemTexts'];
        pages[0] = { ...greeting, work_item: { ...greeting.work_item, title } };
        return lost ? { error: 'Omnigrex could not do this. Try again.' } : { accepted: true, by: ann };
      },
    },
  });
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  const title = page.getByRole('textbox', { name: 'Title' });
  await title.fill('Say hello');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alert')).toContainText('Omnigrex could not do this.');
  lost = false;
  await title.fill('Add a greeting');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(title).toHaveCount(0);
  // The description was never sent, so it is still left out.
  expect(writes.map(({ body }) => body)).toEqual([{ title: 'Say hello' }, { title: 'Add a greeting' }]);
});

test('an edit that is cancelled after its answer was lost shows what Omnigrex has now', async ({ page }) => {
  const pages = [greeting];
  await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/texts': () => {
        pages[0] = { ...greeting, work_item: { ...greeting.work_item, title: 'Say hello' } };
        return { error: 'Omnigrex could not do this. Try again.' };
      },
    },
  });
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  await page.getByRole('textbox', { name: 'Title' }).fill('Say hello');
  await page.getByRole('button', { name: 'Save' }).click();
  await expect(page.getByRole('alert')).toContainText('Omnigrex could not do this.');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Say hello');
});

test('a button keeps the focus when what it sent failed, and sends nothing twice', async ({ page }) => {
  const failed = () => ({ error: 'Omnigrex could not do this. Try again.' });
  const below = '/api/work-items/W-5';
  const writes = await answer(page, {
    pages: [{ ...greeting, mirror: { kind: 'Ticket', key: 'mirror' } }],
    starts: { 'W-5': [{ name: 'delivery', admissible: true, key: 'start:delivery' }] },
    repositories: { repositories: [{ name: 'acme/widgets' }] },
    workflows: { 'acme/widgets': [] },
    writes: Object.fromEntries(
      [`${below}/start`, `${below}/mirror`, `${below}/mirror/link`, `${below}/texts`, '/api/work-items'].map((path) => [
        path,
        failed,
      ]),
    ),
  });
  // What became of a start stays when the form goes, so it stands outside of the region of the form.
  const fails = async (region: string, name: string, path: string, told = region) => {
    const letGo = await hold(page, path);
    const section = page.getByRole('region', { name: region, exact: true });
    const button = (region ? section : page).getByRole('button', { name, exact: true });
    await button.dblclick();
    await expect(page.getByText('Sending')).toBeVisible();
    await expect(button).toBeFocused();
    letGo();
    const alert = (told ? section : page).getByRole('alert');
    await expect(alert).toContainText('Omnigrex could not do this.');
    await expect(button).toBeFocused();
  };
  await page.goto('/work-items/W-5');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await fails('Start a Workflow', 'Start', `${below}/start`, '');
  await fails('Ticket', 'Create a new Ticket', `${below}/mirror`);
  await page.getByLabel('Ticket number').fill('12');
  await fails('Ticket', 'Link this Ticket', `${below}/mirror/link`);
  await page.getByRole('button', { name: 'Edit' }).click();
  await page.getByRole('textbox', { name: 'Title' }).fill('Say hello');
  await fails('Description', 'Save', `${below}/texts`);
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await fails('', 'Create Work Item', '/api/work-items');
  expect(writes.map(({ path }) => path)).toEqual([
    `${below}/start`,
    `${below}/mirror`,
    `${below}/mirror/link`,
    `${below}/texts`,
    '/api/work-items',
  ]);
});

test('an edit that is taken back while it is on its way is not lost', async ({ page }) => {
  await answer(page, {
    pages: [greeting],
    writes: { '/api/work-items/W-5/texts': () => ({ accepted: true, by: ann }) },
  });
  const letGo = await hold(page, '/api/work-items/W-5/texts');
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  const title = page.getByRole('textbox', { name: 'Title' });
  await title.fill('Say hello');
  await title.press('Enter');
  await expect(page.getByText('Sending')).toBeVisible();
  await title.fill('Add a greeting');
  await title.press('Enter');
  letGo();
  await expect(page.getByText('Done, by Ann Nowak.')).toBeVisible();
  await expect(title).toHaveValue('Add a greeting');
});

test('an edit that is not saved stays when the state of the Work Item changes', async ({ page }) => {
  const pages = [greeting];
  await answer(page, {
    pages,
    starts: { 'W-5': [{ name: 'delivery', admissible: true, key: 'start:delivery' }] },
    writes: {
      '/api/work-items/W-5/start': () => {
        pages[0] = {
          ...greeting,
          work_item: { ...greeting.work_item, title: 'Changed meanwhile', state: 'running', workflow: 'delivery' },
        };
        return { accepted: true, by: ann };
      },
    },
  });
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Edit' }).click();
  await page.getByRole('textbox', { name: 'Description' }).fill('Say it in Polish.');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('button', { name: 'Start', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Changed meanwhile');
  await expect(page.getByText('Done, by Ann Nowak.')).toBeVisible();
  await expect(page.getByRole('textbox', { name: 'Description' })).toHaveValue('Say it in Polish.');
});

test('what mirrors a Work Item is asked for with the key of its page, and a second person learns who did', async ({
  page,
}) => {
  const pages: Schemas['WorkItemPage'][] = [{ ...greeting, mirror: { kind: 'Ticket', key: 'mirror' } }];
  const writes = await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/mirror': () => {
        pages[0] = { ...greeting, mirror: { kind: 'Ticket', pending: true } };
        return { accepted: true, by: { kind: 'user', name: 'Carl Berg' }, repeated: 'by_somebody_else' };
      },
    },
  });
  await page.goto('/work-items/W-5');
  await page.getByRole('button', { name: 'Create a new Ticket' }).click();
  await expect(page.getByText('Carl Berg did this before you, so nothing changed now.')).toBeFocused();
  await expect(page.getByText('The Ticket is being created.')).toBeVisible();
  expect(writes.map(({ key }) => key)).toEqual(['mirror']);
});

test('what cannot be mirrored now says why, also when that changed since the page was read', async ({ page }) => {
  const reason = 'W-5 is closed; reopen it first.';
  const pages: Schemas['WorkItemPage'][] = [{ ...greeting, mirror: { kind: 'Ticket', key: 'mirror' } }];
  await answer(page, {
    pages,
    writes: {
      '/api/work-items/W-5/mirror/link': () => {
        pages[0] = { ...greeting, mirror: { kind: 'Ticket', reason } };
        return { accepted: false, reason };
      },
    },
  });
  await page.goto('/work-items/W-5');
  const link = page.getByRole('button', { name: 'Link this Ticket' });
  await page.getByLabel('Ticket number').fill('12');
  await link.click();
  await expect(page.getByRole('alert')).toContainText(reason);
  await expect(link).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Create a new Ticket' })).toBeDisabled();
  await page.reload();
  await expect(page.getByText(reason)).toBeVisible();
  await expect(link).toBeDisabled();
});

test('what became of a creation has the focus, and tells what is left to do', async ({ page }) => {
  await answer(page, {
    repositories: { repositories: [{ name: 'acme/widgets' }] },
    workflows: { 'acme/widgets': ['delivery'] },
    writes: {
      '/api/work-items': () => ({
        accepted: true,
        by: ann,
        reference: 'W-5',
        start: { accepted: false, reason: 'The code host cannot be reached.' },
      }),
    },
  });
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('button', { name: 'Create Work Item' }).click();
  await expect(page.getByRole('status')).toBeFocused();
  await expect(page.getByRole('status')).toContainText('W-5 was created.');
  await expect(page.getByRole('alert')).toContainText('The Workflow was not started');
});

test('the page of a started Work Item does not hide that its Ticket was refused', async ({ page }) => {
  await answer(page, {
    repositories: { repositories: [{ name: 'acme/widgets' }], mirror_kind: 'Ticket' },
    workflows: { 'acme/widgets': ['delivery'] },
    writes: {
      '/api/work-items': () => ({
        accepted: true,
        by: ann,
        reference: 'W-5',
        start: { accepted: true, by: ann },
        mirror: { accepted: false, reason: 'No Ticket can be created now.' },
      }),
    },
  });
  await page.goto('/work-items/new');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('checkbox', { name: /Ticket/ }).check();
  await page.getByRole('button', { name: 'Create Work Item' }).click();
  await expect(page.getByRole('alert')).toContainText('The Ticket was not created');
  await expect(page.getByRole('alert')).toContainText('No Ticket can be created now.');
  await expect(page.getByRole('status')).toContainText('W-5 was created.');
  await expect(page).toHaveURL('/work-items/new');
});

test('a start that somebody else made first says so, and a refused one reads the page again', async ({ page }) => {
  const pages = [greeting];
  const refusal = 'The Attempt of delivery is active.';
  const starts = { 'W-5': [{ name: 'delivery', admissible: true, key: 'start:delivery' }] };
  let refuses = false;
  await answer(page, {
    pages,
    starts,
    writes: {
      '/api/work-items/W-5/start': () => {
        const title = refuses ? 'Read after the refusal' : 'Read after the start';
        pages[0] = { ...greeting, work_item: { ...greeting.work_item, title } };
        return refuses
          ? { accepted: false, reason: refusal }
          : { accepted: true, by: { kind: 'user', name: 'Carl Berg' }, repeated: 'by_somebody_else' };
      },
    },
  });
  await page.goto('/work-items/W-5');
  const start = page.getByRole('button', { name: 'Start', exact: true });
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await start.click();
  await expect(page.getByText('Carl Berg did this before you, so nothing changed now.')).toBeFocused();
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Read after the start');
  refuses = true;
  await start.click();
  await expect(page.getByRole('alert')).toContainText(refusal);
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Read after the refusal');
});

test('Workflows that could not be loaded are loaded again, for a new Work Item and on its page', async ({ page }) => {
  const starts: Record<string, Schemas['WorkflowStart'][] | Schemas['Error']> = {
    'W-5': { error: 'The code host cannot be reached now.' },
  };
  const workflows: Record<string, string[]> = {};
  await answer(page, {
    repositories: { repositories: [{ name: 'acme/widgets' }] },
    workflows,
    starts,
    pages: [greeting],
  });
  await page.goto('/work-items/new');
  await page.getByRole('textbox', { name: 'Title' }).fill('Add a greeting');
  await page.getByRole('combobox', { name: 'Repository' }).selectOption('acme/widgets');
  await expect(page.getByRole('alert')).toContainText('The Workflows could not be loaded');
  workflows['acme/widgets'] = ['delivery'];
  await page.getByRole('button', { name: 'Try again' }).click();
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue('Add a greeting');

  await page.goto('/work-items/W-5');
  await expect(page.getByRole('alert')).toContainText('The code host cannot be reached now.');
  // A repository may have no Workflow for people.
  starts['W-5'] = [];
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('The repository has no Workflow that a person may start.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start', exact: true })).toHaveCount(0);
});

test('what was read of a Work Item stays when it cannot be read again', async ({ page }) => {
  const pages = [greeting];
  await answer(page, {
    pages,
    starts: { 'W-5': [{ name: 'delivery', admissible: true, key: 'start:delivery' }] },
    writes: {
      '/api/work-items/W-5/start': () => {
        pages.length = 0;
        return { accepted: true, by: ann };
      },
    },
  });
  await page.goto('/work-items/W-5');
  await page.getByRole('combobox', { name: 'Workflow' }).selectOption('delivery');
  await page.getByRole('button', { name: 'Start', exact: true }).click();
  const outOfDate = page.getByRole('alert').filter({ hasText: 'The page may be out of date' });
  await expect(outOfDate).toBeVisible();
  await expect(page.getByText('Greet new contributors.')).toBeVisible();
  await expect(page.getByText('Done, by Ann Nowak.')).toBeVisible();
  pages.push({ ...greeting, description: 'Greet them in Polish.' });
  await outOfDate.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByText('Greet them in Polish.')).toBeVisible();
  await expect(page.getByRole('alert')).toHaveCount(0);
});

test('what a person began anywhere on the page stays when something else moves the Work Item', async ({ page }) => {
  const at = '2026-12-02T08:00:00Z';
  const handoff: Schemas['TimelineEntry'] = { kind: 'human_handoff', at, cause: 'The agent is blocked.' };
  const inHandoff: Schemas['WorkItemPage'] = {
    ...greeting,
    work_item: { ...greeting.work_item, state: 'human_handoff', workflow: 'delivery' },
    timeline: [handoff],
    mirror: { kind: 'Ticket', key: 'mirror:0' },
  };
  const pages = [inHandoff];
  const actions = {
    'W-5': { actions: [{ kind: 'resume', admissible: true, key: 'resume-1' }] } as Schemas['ActionList'],
  };
  const starts = {
    'W-5': [
      { name: 'delivery', admissible: true, key: 'start:delivery' },
      { name: 'release', admissible: true, key: 'start:release' },
    ] as Schemas['WorkflowStart'][],
  };
  const writes = await answer(page, {
    pages,
    actions,
    starts,
    writes: {
      '/api/work-items/W-5/comments': () => ({ accepted: true, by: ann }),
      '/api/work-items/W-5/start': () => {
        const active = 'Attempt 2 of the Workflow `delivery` is active.';
        pages[0] = { ...inHandoff, work_item: { ...inHandoff.work_item, state: 'running' }, timeline: [] };
        actions['W-5'] = { actions: [{ kind: 'resume', admissible: false, reason: active, key: 'resume-2' }] };
        starts['W-5'] = starts['W-5'].map((start) => ({ ...start, admissible: false, reason: active }));
        return { accepted: true, by: ann };
      },
    },
  });
  await page.goto('/work-items/W-5');
  const workflow = page.getByRole('combobox', { name: 'Workflow' });
  const note = page.getByRole('textbox', { name: /Note for the agent/ });
  const number = page.getByRole('spinbutton', { name: 'Ticket number' });
  const title = page.getByRole('textbox', { name: 'Title' });
  const comment = page.getByRole('textbox', { name: 'Comment or instruction' });
  await workflow.selectOption('delivery');
  await note.fill('Call it greeting.md.');
  await number.fill('7');
  await page.getByRole('region', { name: 'Description' }).locator('summary').click();
  await page.getByRole('button', { name: 'Edit' }).click();
  await title.fill('Greet everybody');
  await comment.fill('We decided.');
  const others = async () => {
    await expect(note).toHaveValue('Call it greeting.md.');
    await expect(number).toHaveValue('7');
    await expect(title).toHaveValue('Greet everybody');
  };
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(comment).toHaveValue('');
  await expect(workflow).toHaveValue('delivery');
  await others();
  await page.getByRole('button', { name: 'Start', exact: true }).click();
  // The page has read again what the start changed.
  await expect(page.getByRole('button', { name: 'Resume' })).toBeDisabled();
  await others();
  expect(writes.map(({ path }) => path.split('/').at(-1))).toEqual(['comments', 'start']);
});

test('Workflows that cannot be read again stay, and a link leads to its entry also when they load late', async ({
  page,
}) => {
  const at = '2026-12-02T08:00:00Z';
  const comments = Array.from({ length: 30 }, (_, index) => ({
    kind: 'message' as const,
    at,
    author: ann,
    text: `${index}`,
  }));
  const round: Schemas['TimelineEntry'] = {
    kind: 'question_round',
    at,
    author: { kind: 'agent', name: 'Developer' },
    reference: 'R1',
    questions: [{ id: 'tone', text: 'Which tone?' }],
  };
  const starts: Record<string, Schemas['WorkflowStart'][] | Schemas['Error']> = {
    'W-5': Array.from({ length: 60 }, (_, index) => {
      return { name: `flow ${index}`, admissible: false, reason: `Reason ${index}.`, key: `start:${index}` };
    }),
  };
  await answer(page, { pages: [{ ...greeting, timeline: [...comments, round, ...comments] }], starts });
  let load = () => {};
  const loading = new Promise<void>((resolve) => {
    load = resolve;
  });
  await page.route('**/api/work-items/W-5/workflows', async (route) => {
    await loading;
    await route.fallback();
  });
  await withoutScrollAnchoring(page);
  await page.goto('/work-items/W-5#R1');
  const asked = page.getByRole('listitem').getByText('Which tone?');
  await expect(asked).toBeInViewport();
  const start = page.getByRole('region', { name: 'Start a Workflow' });
  await expect(start.getByRole('status')).toHaveText('Loading the Workflows…');
  load();
  await expect(start.getByText('Reason 59.')).toBeAttached();
  await expect(asked).toBeInViewport();

  await page.route('**/api/work-items/W-5/comments', (route) => {
    starts['W-5'] = { error: 'The Code Host cannot be reached now. Try again later.' };
    return route.fulfill({ json: { accepted: true, by: ann } satisfies Schemas['ActionResult'] });
  });
  await page.getByRole('textbox', { name: 'Comment or instruction' }).fill('Yes.');
  await page.getByRole('button', { name: 'Send comment' }).click();
  await expect(start.getByRole('alert')).toContainText('The Code Host cannot be reached now. Try again later.');
  await expect(start.getByText('Reason 59.')).toBeVisible();
});
