import { type ReactNode, useState } from 'react';
import { api, type RepositoryUsage } from '../api/client';
import { Page } from '../components/Page';
import { Title } from '../components/Title';
import { Button } from '../components/ui/button';
import { useCurrent } from '../live/useCurrent';
import { LoadingFailed, Notice } from '../Notice';
import { useTitle } from '../useTitle';
import { amount, sum } from './amounts';
import { CostMeaning, unpricedOf } from './Cost';
import { UsageTable } from './UsageTable';

/** What the agents used, in all, by repository, and by Work Item (UI-Q34). */
export function UsagePage() {
  useTitle('Usage');
  // It adds up every model call that there ever was, so it follows the changes slowly.
  const usage = useCurrent('usage', (signal) => api.GET('/api/usage', { signal }), { pause: 30_000 });
  return (
    <Page title="Usage" name="Usage" follows>
      {usage.status === 'loading' && <p role="status">Loading the usage…</p>}
      {usage.status === 'failed' && <LoadingFailed title="The usage could not be loaded" reason={usage.reason} />}
      {usage.status === 'loaded' &&
        (usage.data.repositories.length === 0 ? (
          <Notice title="No usage yet" text="No agent has reported what it used." />
        ) : (
          <Used repositories={usage.data.repositories} />
        ))}
    </Page>
  );
}

function Used({ repositories }: { repositories: RepositoryUsage[] }) {
  const [tokens, setTokens] = useState(false);
  const costs = repositories.flatMap(({ usage: { cost } }) => cost ?? []);
  const unpriced = unpricedOf(repositories.map(({ usage }) => usage));
  return (
    <>
      <section aria-labelledby="total" className="grid justify-items-start gap-1">
        <h2 id="total" className="text-muted-foreground">
          Total estimated cost
        </h2>
        <p className="text-4xl font-bold tabular-nums">{costs.length > 0 ? amount(sum(costs)) : 'No price'}</p>
        <CostMeaning />
        {unpriced && (
          <p className="text-muted-foreground">
            {costs.length > 0 ? `It does not include ${unpriced} (no price).` : `Without a price: ${unpriced}.`}
          </p>
        )}
        <Button className="mt-3" aria-expanded={tokens} onClick={() => setTokens(!tokens)}>
          {tokens ? 'Hide' : 'Show'} token counts
        </Button>
      </section>
      <Part id="repositories" title="Repositories">
        <UsageTable
          of="Repository"
          tokens={tokens}
          rows={repositories.map(({ repository, usage }) => ({
            key: repository,
            name: repository,
            usage,
          }))}
        />
      </Part>
      <Part id="work-items" title="Work Items">
        <UsageTable
          of="Work Item"
          tokens={tokens}
          rows={repositories.flatMap(({ repository, work_items }) =>
            work_items.map(({ usage, ...workItem }) => ({
              key: workItem.reference,
              name: (
                <>
                  <Title of={workItem} />{' '}
                  <span className="font-normal whitespace-nowrap text-muted-foreground">{workItem.reference}</span>
                </>
              ),
              repository,
              usage,
            })),
          )}
        />
      </Part>
    </>
  );
}

function Part({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  return (
    <section aria-labelledby={id} className="grid min-w-0 gap-3">
      <h2 id={id} className="text-base font-semibold">
        {title}
      </h2>
      {children}
    </section>
  );
}
