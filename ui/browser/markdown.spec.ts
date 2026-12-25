import { answer, expect, type Schemas, test } from './api';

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
});
