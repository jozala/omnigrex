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
  inbox: Schemas['InboxEntry'][];
  /** The references of the Work Items that involve the person. */
  involved: string[];
};

const ann: Schemas['Person'] = {
  user: 'ann',
  name: 'Ann Nowak',
  email: 'ann@corp.example',
  first_seen_at: '2026-12-01T08:00:00Z',
};

const active: Schemas['WorkItemState'][] = ['running', 'waiting_for_input', 'idle'];

/** Answers the API of page with answers, and filters the Work Items by their state as Omnigrex does. What there is not is not found. */
export async function answer(
  page: Page,
  { me = ann, workItems = [], pages = [], plans = {}, inbox = [], involved = [] }: Partial<Answers>,
): Promise<void> {
  await page.route('**/api/me', (route) => route.fulfill({ json: me satisfies Schemas['Person'] }));
  await page.route('**/api/work-items*', (route) => {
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
}

/** A write that the page sent: its idempotency key and its body. */
export type Write = { key: string | undefined; body: unknown };

/**
 * Decides the writes that page sends to `/api/work-items/${path}`, and returns them in their order. `decide` gets the
 * number of the write, from 1 on. The answer to a write that it decides as 'lost' never comes.
 */
export async function decides(
  page: Page,
  path: string,
  decide: (write: number) => Schemas['ActionResult'] | 'lost' | Promise<Schemas['ActionResult'] | 'lost'>,
): Promise<Write[]> {
  const writes: Write[] = [];
  await page.route(`**/api/work-items/${path}`, async (route) => {
    const request = route.request();
    expect(request.method()).toBe('POST');
    writes.push({ key: request.headers()['idempotency-key'], body: request.postDataJSON() });
    const result = await decide(writes.length);
    return result === 'lost' ? route.abort() : route.fulfill({ json: result satisfies Schemas['ActionResult'] });
  });
  return writes;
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
