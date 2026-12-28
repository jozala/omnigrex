import type { Locator, Page } from '@playwright/test';
import { filledIn, main } from './acting';
import { answer, expect, type Schemas, test, type Write } from './api';
import { ann, expectFits, sizes } from './reading';

// Slice D6 of the redesign: the form for a new Work Item (RD-2, RD-13; redesign plan section 3.5). It asks for title and
// description first, and then for repository, Workflow, and Issue in one compact group. What it does stays that of M9
// (UI-Q4, Q15, Q28, Q29), which starting.spec.ts and startingEdges.spec.ts cover, too.
// The provider supplies the word for the Issue. Here it is a Ticket, which the page cannot know.

const repositories: Schemas['RepositoryList'] = {
  repositories: [{ name: 'acme/gadgets' }, { name: 'acme/widgets' }],
  mirror_kind: 'Ticket',
};
const workflows = { 'acme/gadgets': ['audit'], 'acme/widgets': ['delivery', 'planning'] };
const created: Schemas['WorkItemPage'] = {
  work_item: { reference: 'W-5', title: 'Add a greeting', repository: 'acme/widgets', state: 'not_started' },
  description: 'Greet new contributors.',
  timeline: [],
  plan_revisions: [],
};
const accepted = { accepted: true, by: ann };

/** Answers with what the form offers, and its write with decide. */
const offers = (
  page: Page,
  decide: (write: Write) => Schemas['CreationResult'] | Schemas['Error'] = () => ({ ...accepted, reference: 'W-5' }),
) => answer(page, { repositories, workflows, pages: [created], writes: { '/api/work-items': decide } });

const fieldsOf = (page: Page) => ({
  title: main(page).getByRole('textbox', { name: 'Title', exact: true }),
  description: main(page).getByRole('textbox', { name: 'Description', exact: true }),
  repository: main(page).getByRole('combobox', { name: 'Repository', exact: true }),
  workflow: main(page).getByRole('combobox', { name: 'Workflow', exact: true }),
  ticket: main(page).getByRole('checkbox', { name: /Ticket/ }),
  create: main(page).getByRole('button', { name: 'Create Work Item' }),
});

/** The box around all of locators. */
async function around(...locators: Locator[]) {
  const boxes = await Promise.all(locators.map((locator) => locator.boundingBox()));
  const known = boxes.filter((box) => box !== null);
  expect(known).toHaveLength(locators.length);
  return {
    top: Math.min(...known.map(({ y }) => y)),
    bottom: Math.max(...known.map(({ y, height }) => y + height)),
  };
}

for (const [size, viewport] of sizes) {
  // At a desk with everything, and on a phone with nothing but what it needs.
  const everything = size === 'desktop';

  test(`work-item-created-from-new-form: title and description first, on a ${size}`, async ({ page }) => {
    await page.setViewportSize(viewport);
    const writes = await offers(page);
    await page.goto('/');
    await page.getByRole('link', { name: 'New Work Item', exact: true }).click();
    await expect(page).toHaveURL('/work-items/new');
    await expect(main(page).getByRole('heading', { name: 'New Work Item', level: 1 })).toBeVisible();
    const { title, description, repository, workflow, ticket, create } = fieldsOf(page);
    await expect(create).toBeVisible();

    // What a person sees from top to bottom.
    const [first, second, group, last] = [
      await around(title),
      await around(description),
      await around(repository, workflow, ticket),
      await around(create),
    ];
    expect(first.bottom, 'the title stands above the description').toBeLessThanOrEqual(second.top);
    expect(second.bottom, 'the description stands above the group').toBeLessThanOrEqual(group.top);
    expect(group.top, 'the group does not stand below the button').toBeLessThan(last.bottom);
    expect(group.bottom - group.top, 'the height of the group').toBeLessThanOrEqual(everything ? 200 : 240);

    // What they reach from there with the keyboard alone, with nothing between.
    await title.focus();
    await page.keyboard.type('Add a greeting');
    await page.keyboard.press('Tab');
    await expect(description).toBeFocused();
    await page.keyboard.type('Greet new contributors.');
    await page.keyboard.press('Tab');
    await expect(repository).toBeFocused();
    await repository.selectOption('acme/widgets');
    await expect(workflow.getByRole('option', { name: 'delivery' })).toHaveCount(1);
    await expect(workflow.getByRole('option', { name: 'audit' })).toHaveCount(0);
    await page.keyboard.press('Tab');
    await expect(workflow).toBeFocused();
    if (everything) {
      await workflow.selectOption('delivery');
    }
    await page.keyboard.press('Tab');
    await expect(ticket).toBeFocused();
    if (everything) {
      await page.keyboard.press('Space');
    }
    await expect(ticket).toBeChecked({ checked: everything });
    await page.keyboard.press('Tab');
    await expect(create).toBeFocused();
    await expectFits(page);

    expect(writes, 'what was sent before the button was used').toEqual([]);
    await create.dblclick();
    await expect(page).toHaveURL('/work-items/W-5');
    await expect(main(page).getByRole('heading', { name: 'Add a greeting', level: 1 })).toBeVisible();
    expect(writes).toEqual([
      {
        path: '/api/work-items',
        key: expect.stringMatching(/./),
        body: {
          title: 'Add a greeting',
          description: 'Greet new contributors.',
          repository: 'acme/widgets',
          ...(everything && { workflow: 'delivery', mirror: true }),
        },
      },
    ]);
  });
}

test('work-item-created-from-new-form: only its button that creates is filled', async ({ page }) => {
  await offers(page);
  await page.goto('/work-items/new');
  await expect(fieldsOf(page).create).toBeVisible();
  expect(await filledIn(main(page))).toEqual(['Create Work Item']);
});

// These hold today already, and the slice must not lose them.

test('everything that a person chose stays when a creation failed or was refused, and only the same keeps its key', async ({
  page,
}) => {
  const answers: (Schemas['CreationResult'] | Schemas['Error'])[] = [
    { error: 'Omnigrex could not do it. Try again.' },
    { accepted: false, reason: 'acme/widgets is not installed any more.' },
    { ...accepted, reference: 'W-5' },
  ];
  const writes = await offers(page, () => answers.shift() ?? { error: 'There was one write too many.' });
  await page.goto('/work-items/new');
  const { title, description, repository, workflow, ticket, create } = fieldsOf(page);
  await title.fill('Add a greeting');
  await description.fill('Greet new contributors.');
  await repository.selectOption('acme/widgets');
  await workflow.selectOption('planning');
  await ticket.check();
  const expectAll = async () => {
    await expect(title).toHaveValue('Add a greeting');
    await expect(description).toHaveValue('Greet new contributors.');
    await expect(repository).toHaveValue('acme/widgets');
    await expect(workflow).toHaveValue('planning');
    await expect(ticket).toBeChecked();
  };
  for (const told of ['Omnigrex could not do it. Try again.', 'acme/widgets is not installed any more.']) {
    await create.click();
    await expect(page.getByRole('alert')).toContainText(told);
    await expectAll();
  }
  await title.fill('Add a greeting in Polish');
  await create.click();
  await expect(page).toHaveURL('/work-items/W-5');
  const [failed, repeated, changed] = writes;
  expect(writes).toHaveLength(3);
  expect(repeated).toEqual(failed);
  expect(changed?.key).not.toBe(failed?.key);
  expect(changed?.body).toEqual({
    title: 'Add a greeting in Polish',
    description: 'Greet new contributors.',
    repository: 'acme/widgets',
    workflow: 'planning',
    mirror: true,
  });
});

test('without a repository nothing is sent, and the page leads to that field', async ({ page }) => {
  const writes = await offers(page);
  await page.goto('/work-items/new');
  const { title, repository } = fieldsOf(page);
  await title.fill('Add a greeting');
  await title.press('Enter');
  await expect(repository).toBeFocused();
  await expect(page).toHaveURL('/work-items/new');
  expect(writes).toEqual([]);
});

test('another repository takes the Workflow of the first one back, and nothing else', async ({ page }) => {
  const writes = await offers(page);
  await page.goto('/work-items/new');
  const { title, repository, workflow, ticket, create } = fieldsOf(page);
  await title.fill('Add a greeting');
  await repository.selectOption('acme/widgets');
  await workflow.selectOption('delivery');
  await ticket.check();
  await repository.selectOption('acme/gadgets');
  await expect(workflow.getByRole('option', { name: 'audit' })).toHaveCount(1);
  await expect(title).toHaveValue('Add a greeting');
  await expect(ticket).toBeChecked();
  await create.click();
  await expect(page).toHaveURL('/work-items/W-5');
  expect(writes.map(({ body }) => body)).toEqual([
    { title: 'Add a greeting', description: '', repository: 'acme/gadgets', mirror: true },
  ]);
});
