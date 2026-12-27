import { api, type RepositoryUsage } from '../api/client';
import { useCurrent } from '../live/useCurrent';
import { LoadingFailed, Notice } from '../Notice';
import { useTitle } from '../useTitle';
import { CostMeaning, UsageCells, UsageHeaders } from './figures';

/** What the agents used, by repository and Work Item (UI-Q34). */
export function UsagePage() {
  useTitle('Usage');
  // It adds up every model call that there ever was, so it follows the changes slowly.
  const usage = useCurrent('usage', (signal) => api.GET('/api/usage', { signal }), { pause: 30_000 });
  return (
    <>
      <nav>
        <a href="/">All Work Items</a>
      </nav>
      <h1>Usage</h1>
      {usage.status === 'loading' && <p role="status">Loading the usage…</p>}
      {usage.status === 'failed' && <LoadingFailed title="The usage could not be loaded" reason={usage.reason} />}
      {usage.status === 'loaded' &&
        (usage.data.repositories.length === 0 ? (
          <Notice title="No usage yet" text="No agent has reported what it used." />
        ) : (
          <>
            <CostMeaning />
            <Repositories repositories={usage.data.repositories} />
            <WorkItems repositories={usage.data.repositories} />
          </>
        ))}
    </>
  );
}

function Repositories({ repositories }: { repositories: RepositoryUsage[] }) {
  return (
    <section className="wide" aria-labelledby="repositories">
      <h2 id="repositories">Repositories</h2>
      <div className="table">
        <table className="work-items">
          <thead>
            <tr>
              <th scope="col">Repository</th>
              <UsageHeaders />
            </tr>
          </thead>
          <tbody>
            {repositories.map(({ repository, usage }) => (
              <tr key={repository}>
                <th scope="row">{repository}</th>
                <UsageCells usage={usage} />
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function WorkItems({ repositories }: { repositories: RepositoryUsage[] }) {
  return (
    <section className="wide" aria-labelledby="work-items">
      <h2 id="work-items">Work Items</h2>
      <div className="table">
        <table className="work-items">
          <thead>
            <tr>
              <th scope="col">Work Item</th>
              <th scope="col">Repository</th>
              <UsageHeaders />
            </tr>
          </thead>
          <tbody>
            {repositories.flatMap(({ repository, work_items }) =>
              work_items.map(({ reference, title, usage }) => (
                <tr key={reference}>
                  <th scope="row">
                    <span className="reference">{reference}</span> <a href={`/work-items/${reference}`}>{title}</a>
                  </th>
                  <td data-label="Repository">{repository}</td>
                  <UsageCells usage={usage} />
                </tr>
              )),
            )}
          </tbody>
        </table>
      </div>
    </section>
  );
}
