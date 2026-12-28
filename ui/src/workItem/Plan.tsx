import { api } from '../api/client';
import { HeadingsUnder, Markdown } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';

/** The whole text of one plan revision, at an address of its own, so that a person can keep or send it. */
export function Plan({ reference, revision }: { reference: string; revision: string }) {
  const plan = useLoaded(`${reference} ${revision}`, (signal) =>
    api.GET('/api/work-items/{reference}/plan-revisions/{revision}', {
      params: { path: { reference, revision } },
      signal,
    }),
  );
  useTitle(`Plan ${revision} of ${reference}`);
  return (
    <>
      <nav>
        <a href={`/work-items/${reference}#plan-revisions`}>Back to {reference}</a>
      </nav>
      <h1>
        Plan {revision} of {reference}
      </h1>
      {plan.status === 'loading' && <p role="status">Loading the plan…</p>}
      {plan.status === 'failed' && <LoadingFailed title="The plan could not be loaded" reason={plan.reason} />}
      {plan.status === 'loaded' && (
        <HeadingsUnder value={1}>
          <Markdown text={plan.data.text} file />
        </HeadingsUnder>
      )}
    </>
  );
}
