import { useEffect } from 'react';
import { api } from '../api/client';
import { Markdown } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { WorkItemUsage } from '../usage/WorkItemUsage';
import { useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { Facts } from './Facts';
import { PlanRevisions } from './PlanRevisions';
import { Timeline } from './Timeline';

/** One Work Item with all that was said and done about it (UI-Q7). */
export function WorkItemPage({ reference }: { reference: string }) {
  const page = useLoaded(reference, (signal) =>
    api.GET('/api/work-items/{reference}', { params: { path: { reference } }, signal }),
  );
  const title = page.status === 'loaded' ? page.data.work_item.title : '';
  useTitle(`${reference} ${title}`.trim());
  const loaded = page.status === 'loaded';
  // The browser looks for the entry of the address before the page has it, so it has to go there again.
  useEffect(() => {
    if (loaded && window.location.hash) {
      window.location.replace(window.location.hash);
    }
  }, [loaded]);
  return (
    <>
      <nav>
        <a href="/">All Work Items</a>
      </nav>
      <h1>
        <span className="reference">{reference}</span> {title}
      </h1>
      {page.status === 'loading' && <p role="status">Loading the Work Item…</p>}
      {page.status === 'failed' && <LoadingFailed title="The Work Item could not be loaded" reason={page.reason} />}
      {page.status === 'loaded' && (
        <>
          <Facts workItem={page.data.work_item} />
          <section aria-labelledby="description">
            <h2 id="description">Description</h2>
            {page.data.description ? (
              <Markdown text={page.data.description} />
            ) : (
              <p className="meaning">There is no description.</p>
            )}
          </section>
          {page.data.plan_revisions.length > 0 && <PlanRevisions revisions={page.data.plan_revisions} />}
          {page.data.work_item.usage && (
            <WorkItemUsage usage={page.data.work_item.usage} stages={page.data.stage_usage ?? []} />
          )}
          <Timeline entries={page.data.timeline} />
        </>
      )}
    </>
  );
}
