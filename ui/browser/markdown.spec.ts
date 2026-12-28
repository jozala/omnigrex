import { answer, expect, type Schemas, test } from './api';
import { leaveReview, openReview } from './forms';
import { withoutRoles } from './reading';

const logo: Schemas['WorkItem'] = {
  reference: 'W-1',
  title: 'Add a logo',
  repository: 'acme/widgets',
  state: 'not_started',
};

const open = async (page: Parameters<typeof answer>[0], description: string) => {
  await answer(page, { pages: [{ work_item: logo, description, timeline: [], plan_revisions: [] }] });
  await page.goto('/work-items/W-1');
  await expect(page.getByRole('heading', { name: 'Description' })).toBeVisible();
};

test('an image is a link, and the page loads nothing from another site', async ({ page }) => {
  const elsewhere: string[] = [];
  page.on('request', (request) => {
    if (new URL(request.url()).hostname.endsWith('.example')) {
      elsewhere.push(request.url());
    }
  });
  await open(
    page,
    [
      '![A sketch of the logo](https://images.example/sketch.png)',
      '![](https://images.example/nameless.png)',
      '[![The build](https://images.example/badge.svg)](https://ci.example/build)',
      '![A drawing in the repository](docs/drawing.png)',
      '![A script](javascript:run)',
    ].join('\n\n'),
  );

  for (const [name, href] of [
    ['A sketch of the logo', 'https://images.example/sketch.png'],
    ['Image', 'https://images.example/nameless.png'],
    ['The build', 'https://ci.example/build'],
  ] as const) {
    await expect(page.getByRole('link', { name, exact: true })).toHaveAttribute('href', href);
  }
  for (const text of ['A drawing in the repository', 'A script']) {
    await expect(page.getByText(text)).toBeVisible();
    await expect(page.getByRole('link', { name: text })).toHaveCount(0);
  }
  await expect(page.locator('main img')).toHaveCount(0);
  expect(elsewhere).toEqual([]);
});

test('a link opens safely and leads to another site or a person only', async ({ page }) => {
  await open(
    page,
    '[site](https://docs.example/) [person](mailto:bob@corp.example) [file](../README.md) [file two](//evil.example/a)',
  );

  for (const [name, href] of [
    ['site', 'https://docs.example/'],
    ['person', 'mailto:bob@corp.example'],
  ] as const) {
    const link = page.getByRole('link', { name, exact: true });
    await expect(link).toHaveAttribute('href', href);
    await expect(link).toHaveAttribute('rel', 'noopener noreferrer');
    await expect(link).toHaveAttribute('target', '_blank');
  }
  await expect(page.getByText('file two')).toBeVisible();
  await expect(page.getByRole('link', { name: 'file' })).toHaveCount(0);
});

test('tables are rendered, and headings go below that of their section', async ({ page }) => {
  await open(page, '# Colours\n\n| Part | Colour |\n| --- | --: |\n| Letters | blue |');

  await expect(page.getByRole('heading', { name: 'Colours', level: 3 })).toBeVisible();
  await expect(page.getByRole('row', { name: 'Letters blue' })).toBeVisible();
  expect(await withoutRoles(page)).toEqual([]);
});

test('a single line break breaks the line as in a comment, and not in a plan, which is a file', async ({ page }) => {
  const text = 'One line\nand another.';
  await answer(page, {
    pages: [{ work_item: logo, description: text, timeline: [], plan_revisions: [] }],
    plans: { P1: text },
  });
  await page.goto('/work-items/W-1');
  await expect(page.getByText('One line')).toHaveText(text, { useInnerText: true });
  await expect(page.locator('.markdown br')).toHaveCount(1);
  await page.goto('/work-items/W-1?plan=P1');
  await expect(page.getByText('One line and another.')).toBeVisible();
  await expect(page.locator('.markdown br')).toHaveCount(0);
});

test('a footnote and its reference lead to each other, also when two texts name theirs alike', async ({ page }) => {
  const text = (name: string) => `The ${name}[^1].\n\n[^1]: Note on the ${name}.`;
  const at = '2026-12-20T09:00:00Z';
  const timeline: Schemas['TimelineEntry'][] = [
    { kind: 'message', at, author: { kind: 'user', name: 'Ann Nowak' }, text: text('size') },
  ];
  await answer(page, {
    pages: [{ work_item: logo, description: text('colour'), timeline, plan_revisions: [] }],
  });
  await page.goto('/work-items/W-1');

  const entry = page.getByRole('article');
  const reference = entry.getByRole('link', { name: '1', exact: true });
  await expect(reference).toHaveAccessibleDescription('Footnotes');
  await reference.click();
  await expect(page.locator(':target')).toContainText('Note on the size.');
  await entry.getByRole('link', { name: 'Back to reference 1' }).click();
  await expect(page.locator(':target')).toHaveText('1');
  await expect(page).toHaveURL(/#/);
  const ids = await page.evaluate(() => [...document.querySelectorAll('[id]')].map(({ id }) => id));
  expect(new Set(ids).size, ids.join(' ')).toBe(ids.length);
});

test('a link to another page of Omnigrex does not leave it, and keeps what the person writes', async ({ page }) => {
  await answer(page, {});
  await page.goto('/');
  const { origin, hostname } = new URL(page.url());
  // What another port serves is not Omnigrex.
  const description = [
    `Like ${origin}/work-items/W-12, but not [there](http://${hostname}:1/work-items/W-12).`,
    // The browser takes this one as relative to the page.
    `[Here](${new URL(origin).protocol}W-12)`,
  ].join('\n\n');
  await answer(page, {
    pages: [{ work_item: logo, description, timeline: [], plan_revisions: [] }],
    actions: { 'W-1': { actions: [], review_commit: 'a'.repeat(40) } },
  });
  await page.goto('/work-items/W-1');

  await expect(page.getByRole('link', { name: 'there' })).toHaveAccessibleDescription('Leaves Omnigrex');
  const draft = (await openReview(page)).getByRole('textbox', { name: 'Text', exact: true });
  await draft.fill('Greet them by name.');
  await leaveReview(page);
  for (const name of [`${origin}/work-items/W-12`, 'Here']) {
    const link = page.getByRole('link', { name, exact: true });
    await expect(link).toHaveJSProperty('href', `${origin}/work-items/W-12`);
    await expect(link).toHaveAccessibleDescription('');
    await expect(link.locator('svg')).toHaveCount(0);
    const opened = page.context().waitForEvent('page');
    await link.click();
    const other = await opened;
    await expect(other).toHaveURL('/work-items/W-12');
    await other.close();
    await openReview(page);
    await expect(draft).toHaveValue('Greet them by name.');
    await leaveReview(page);
  }
});
