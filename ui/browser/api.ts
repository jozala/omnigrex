import { test as base, type Page, type Request } from '@playwright/test';
import type { components, paths } from '../src/api/schema';

export type Schemas = components['schemas'];

// The answers of the API are typed by the generated client, so a change of the contract shows here, too.
type Answers = {
  me: paths['/api/me']['get']['responses'][200]['content']['application/json'];
  workItems: Schemas['WorkItem'][];
  pages: Schemas['WorkItemPage'][];
  /** The texts of the plan revisions of each of the pages, by their references. */
  plans: Record<string, string>;
  inbox: Schemas['InboxEntry'][];
  /** The references of the Work Items that involve the person. */
  involved: string[];
  /** The actions of each of the pages, by the references of the Work Items, or the reason why Omnigrex failed to list them. */
  actions: Record<string, Schemas['ActionList'] | { unreachable: string }>;
  repositories: Schemas['RepositoryList'];
  /** The Workflows that a person may start in each repository, by its name. */
  workflows: Record<string, string[]>;
  /** The Workflows that each Work Item offers, by its reference, or why they cannot be read. */
  starts: Record<string, Schemas['WorkflowStart'][] | Schemas['Error']>;
  /** What the writes to each path below /api/work-items are answered with. */
  writes: Record<string, (write: Write) => Schemas['ActionResult'] | Schemas['CreationResult'] | Schemas['Error']>;
  usage: Schemas['RepositoryUsage'][];
};

/** What a write sent: its idempotency key and its body. */
type Sent = { key: string | undefined; body: unknown };

/** A write as the API got it. */
export type Write = Sent & { path: string };

const sentBy = (request: Request): Sent => ({
  key: request.headers()['idempotency-key'],
  body: request.postDataJSON(),
});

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
    inbox = [],
    involved = [],
    actions = {},
    repositories = { repositories: [] },
    workflows = {},
    starts = {},
    writes = {},
    usage = [],
  }: Partial<Answers>,
): Promise<Write[]> {
  const made: Write[] = [];
  await page.route('**/api/me', (route) => route.fulfill({ json: me satisfies Schemas['Person'] }));
  await page.route('**/api/usage', (route) =>
    route.fulfill({ json: { repositories: usage } satisfies Schemas['UsageByRepository'] }),
  );
  await page.route('**/api/work-items*', (route) => {
    if (route.request().method() !== 'GET') {
      return route.fallback();
    }
    const state = new URL(route.request().url()).searchParams.get('state');
    const listed = workItems.filter((item) => (state === null ? active.includes(item.state) : item.state === state));
    return route.fulfill({ json: { work_items: listed } satisfies Schemas['WorkItemList'] });
  });
  await page.route('**/api/inbox*', (route) => {
    const mine = new URL(route.request().url()).searchParams.get('involving_me') === 'true';
    const entries = inbox.filter(({ work_item }) => !mine || involved.includes(work_item.reference));
    return route.fulfill({ json: { entries } satisfies Schemas['Inbox'] });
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
  await page.route(/\/api\/work-items\/[^/]+\/actions$/, (route) => {
    const [reference = ''] = new URL(route.request().url()).pathname.split('/').slice(3);
    if (!pages.some((candidate) => candidate.work_item.reference === reference)) {
      return route.fulfill({ status: 404, json: missing(`Work Item ${reference}`) });
    }
    const listed = actions[reference] ?? { actions: [] };
    return 'unreachable' in listed
      ? route.fulfill({ status: 500, json: { error: listed.unreachable } satisfies Schemas['Error'] })
      : route.fulfill({ json: listed satisfies Schemas['ActionList'] });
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
    const write = { path, ...sentBy(request) };
    made.push(write);
    const json = decide(write);
    return route.fulfill({ status: 'error' in json ? 500 : 200, json });
  });
  return made;
}

/** Answers the writes of page one after another with results, a string for a Code Host that cannot be reached. Returns the writes, to which it adds each one that comes. One without a result left fails the test. */
export async function answerWrites(page: Page, ...results: (Schemas['ActionResult'] | string)[]): Promise<Write[]> {
  const writes: Write[] = [];
  await page.route(/\/api\/work-items\/[^/]+\/.+$/, (route) => {
    const request = route.request();
    const result = request.method() === 'POST' ? results.shift() : undefined;
    if (result === undefined) {
      return route.fallback();
    }
    const path = decodeURIComponent(new URL(request.url()).pathname);
    writes.push({ path, ...sentBy(request) });
    return typeof result === 'string'
      ? route.fulfill({ status: 503, json: { error: result } satisfies Schemas['Error'] })
      : route.fulfill({ json: result });
  });
  return writes;
}

/**
 * Decides the writes that page sends to `/api/work-items/${path}`, and returns them in their order. `decide` gets the
 * number of the write, from 1 on. The answer to a write that it decides as 'lost' never comes.
 */
export async function decides(
  page: Page,
  path: string,
  decide: (write: number) => Schemas['ActionResult'] | 'lost' | Promise<Schemas['ActionResult'] | 'lost'>,
): Promise<Sent[]> {
  const writes: Sent[] = [];
  await page.route(`**/api/work-items/${path}`, async (route) => {
    const request = route.request();
    expect(request.method()).toBe('POST');
    writes.push(sentBy(request));
    const result = await decide(writes.length);
    return result === 'lost' ? route.abort() : route.fulfill({ json: result satisfies Schemas['ActionResult'] });
  });
  return writes;
}

/** Has page not keep what is on the screen there when something above it grows, as not every browser does. */
export async function withoutScrollAnchoring(page: Page): Promise<void> {
  await page.addInitScript(() => {
    document.addEventListener('DOMContentLoaded', () => {
      document.documentElement.style.overflowAnchor = 'none';
    });
  });
}

/**
 * Checks that page shows its tables as tables, or as cards. Which of them depends on the width of the contents, and a test
 * that measures the one would pass on the other without looking at it.
 */
export async function expectTables(page: Page, as: 'tables' | 'cards'): Promise<void> {
  const tables = page.locator('main table.work-items');
  await expect(tables.first()).toBeVisible();
  for (const table of await tables.all()) {
    await expect(table, `shown as ${as}`).toHaveCSS('display', as === 'tables' ? 'table' : 'block');
  }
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
      // The event stream stays without an answer, on which nothing may wait. browser/events.ts has one that answers.
      await page.route('**/api/events', () => {});
      await use(undefined);
      base.expect(problems).toEqual([]);
    },
    { auto: true },
  ],
});

export const expect = base.expect;
