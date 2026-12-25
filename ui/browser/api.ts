import { test as base, type Page } from '@playwright/test';
import type { components, paths } from '../src/api/schema';

type Schemas = components['schemas'];

// The answers of the API are typed by the generated client, so a change of the contract shows here, too.
type Answers = {
  me: paths['/api/me']['get']['responses'][200]['content']['application/json'];
  workItems: Schemas['WorkItem'][];
};

const ann: Schemas['Person'] = {
  user: 'ann',
  name: 'Ann Nowak',
  email: 'ann@corp.example',
  first_seen_at: '2026-12-01T08:00:00Z',
};

const active: Schemas['WorkItemState'][] = ['running', 'waiting_for_input', 'idle'];

/** Answers the API of page with answers, and filters the Work Items by their state as Omnigrex does. */
export async function answer(page: Page, { me = ann, workItems = [] }: Partial<Answers>): Promise<void> {
  await page.route('**/api/me', (route) => route.fulfill({ json: me satisfies Schemas['Person'] }));
  await page.route('**/api/work-items*', (route) => {
    const state = new URL(route.request().url()).searchParams.get('state');
    const listed = workItems.filter((item) => (state === null ? active.includes(item.state) : item.state === state));
    return route.fulfill({ json: { work_items: listed } satisfies Schemas['WorkItemList'] });
  });
}

/** A test that fails when the page raises an error, breaks the policy of Omnigrex, or asks for something that the test does not answer. */
export const test = base.extend<{ unanswered: undefined }>({
  unanswered: [
    async ({ page }, use) => {
      const problems: string[] = [];
      page.on('pageerror', (error) => problems.push(error.message));
      page.on('console', (message) => {
        if (message.text().includes('Content Security Policy')) {
          problems.push(message.text());
        }
      });
      page.on('response', (response) => {
        if (response.request().isNavigationRequest() && !response.headers()['content-security-policy']) {
          problems.push(`${response.url()} has no Content-Security-Policy`);
        }
      });
      await page.route('**/api/**', (route) => {
        problems.push(`no answer for ${route.request().url()}`);
        return route.abort();
      });
      await use(undefined);
      base.expect(problems).toEqual([]);
    },
    { auto: true },
  ],
});

export const expect = base.expect;
