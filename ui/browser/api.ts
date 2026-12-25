import { test as base, type Page } from '@playwright/test';
import type { components, paths } from '../src/api/schema';

export type Schemas = components['schemas'];

// The answers of the API are typed by the generated client, so a change of the contract shows here, too.
type Answers = {
  me: paths['/api/me']['get']['responses'][200]['content']['application/json'];
  workItems: Schemas['WorkItem'][];
  pages: Schemas['WorkItemPage'][];
  /** The texts of the plan revisions of each of the pages, by their references. */
  plans: Record<string, string>;
  repositories: Schemas['RepositoryList'];
  /** The Workflows that a person may start in each repository, by its name. */
  workflows: Record<string, string[]>;
  /** The Workflows that each Work Item offers, by its reference, or why they cannot be read. */
  starts: Record<string, Schemas['WorkflowStart'][] | Schemas['Error']>;
  /** What the writes to each path below /api/work-items are answered with. */
  writes: Record<string, (write: Write) => Schemas['ActionResult'] | Schemas['CreationResult'] | Schemas['Error']>;
};

/** A write that the page made. */
export type Write = { path: string; key: string | undefined; body: unknown };

const ann: Schemas['Person'] = {
  user: 'ann',
  name: 'Ann Nowak',
  email: 'ann@corp.example',
  first_seen_at: '2026-12-01T08:00:00Z',
};

const active: Schemas['WorkItemState'][] = ['running', 'waiting_for_input', 'idle'];

/**
 * Answers the API of page with answers, and filters the Work Items by their state as Omnigrex does. What there is not is not found.
 * It returns the writes that the page makes from then on.
 */
export async function answer(
  page: Page,
  {
    me = ann,
    workItems = [],
    pages = [],
    plans = {},
    repositories = { repositories: [] },
    workflows = {},
    starts = {},
    writes = {},
  }: Partial<Answers>,
): Promise<Write[]> {
  const made: Write[] = [];
  await page.route('**/api/me', (route) => route.fulfill({ json: me satisfies Schemas['Person'] }));
  await page.route('**/api/work-items*', (route) => {
    if (route.request().method() !== 'GET') {
      return route.fallback();
    }
    const state = new URL(route.request().url()).searchParams.get('state');
    const listed = workItems.filter((item) => (state === null ? active.includes(item.state) : item.state === state));
    return route.fulfill({ json: { work_items: listed } satisfies Schemas['WorkItemList'] });
  });
  await page.route(/\/api\/work-items\/[^/]+(\/plan-revisions\/[^/]+)?$/, (route) => {
    const [reference = '', , revision] = new URL(route.request().url()).pathname.split('/').slice(3);
    const found = pages.find((candidate) => candidate.work_item.reference === reference);
    if (found === undefined) {
      return route.fulfill({ status: 404, json: missing(`Work Item ${reference}`) });
    }
    if (revision === undefined) {
      return route.fulfill({ json: found satisfies Schemas['WorkItemPage'] });
    }
    const text = plans[revision];
    return text === undefined
      ? route.fulfill({ status: 404, json: missing(`plan revision ${revision}`) })
      : route.fulfill({ json: { reference: revision, text } satisfies Schemas['PlanText'] });
  });
  await page.route('**/api/repositories', (route) => route.fulfill({ json: repositories }));
  await page.route('**/api/workflows?*', (route) => {
    const offered = workflows[new URL(route.request().url()).searchParams.get('repository') ?? ''];
    return offered === undefined
      ? route.fulfill({ status: 404, json: missing('such repository') })
      : route.fulfill({ json: { workflows: offered.map((name) => ({ name })) } satisfies Schemas['WorkflowList'] });
  });
  await page.route(/\/api\/work-items\/[^/]+\/workflows$/, (route) => {
    const offered = starts[new URL(route.request().url()).pathname.split('/')[3] ?? ''] ?? [];
    return 'error' in offered
      ? route.fulfill({ status: 503, json: offered })
      : route.fulfill({ json: { workflows: offered } satisfies Schemas['WorkflowStartList'] });
  });
  await page.route(/\/api\/work-items(\/.*)?$/, (route) => {
    const request = route.request();
    const path = new URL(request.url()).pathname;
    const decide = writes[path];
    if (request.method() !== 'POST' || decide === undefined) {
      return route.fallback();
    }
    const write = { path, key: request.headers()['idempotency-key'], body: request.postDataJSON() };
    made.push(write);
    const json = decide(write);
    return route.fulfill({ status: 'error' in json ? 500 : 200, json });
  });
  return made;
}

function missing(what: string): Schemas['Error'] {
  return { error: `There is no ${what}.` };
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
