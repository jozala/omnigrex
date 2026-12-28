import { api } from '../api/client';
import { Page } from '../components/Page';
import { HeadingsUnder, Markdown } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { At } from './At';

/** The whole text of one plan revision, at an address of its own, so that a person can keep or send it. */
export function Plan({ reference, revision }: { reference: string; revision: string }) {
  const plan = useLoaded(`${reference} ${revision}`, (signal) =>
    api.GET('/api/work-items/{reference}/plan-revisions/{revision}', {
      params: { path: { reference, revision } },
      signal,
    }),
  );
  // Only the Work Item tells when it was written. The text can be read without that.
  const workItem = useLoaded(reference, (signal) =>
    api.GET('/api/work-items/{reference}', { params: { path: { reference } }, signal }),
  );
  const about =
    workItem.status === 'loaded' && workItem.data.plan_revisions.find((known) => known.reference === revision);
  const title = `Plan ${revision} of ${reference}`;
  useTitle(title);
  return (
    <Page
      title={title}
      name={`Plan ${revision}`}
      way={[{ name: reference, href: `/work-items/${reference}#plan-revisions` }]}
      below={
        // Its place is there from the beginning, so that the text does not move. On a small phone it needs two lines.
        <p className="min-h-[2lh] text-muted-foreground @min-[22rem]/page:min-h-lh">
          {about && (
            <>
              Written <At time={about.written_at} />, {about.published ? 'published' : 'not published'}
            </>
          )}
        </p>
      }
    >
      {plan.status === 'loading' && <p role="status">Loading the plan…</p>}
      {plan.status === 'failed' && <LoadingFailed title="The plan could not be loaded" reason={plan.reason} />}
      {plan.status === 'loaded' && (
        <HeadingsUnder value={1}>
          {/* As wide as a text can be read. */}
          <div className="max-w-3xl min-w-0">
            <Markdown text={plan.data.text} file />
          </div>
        </HeadingsUnder>
      )}
    </Page>
  );
}
