import { useEffect, useReducer } from 'react';
import { api } from '../api/client';
import { Markdown } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { latest, useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { Actions } from './Actions';
import { Facts } from './Facts';
import { PlanRevisions } from './PlanRevisions';
import { ReviewForm } from './ReviewForm';
import { Timeline } from './Timeline';

/** One Work Item with all that was said and done about it (UI-Q7), and what a person can do with it (UI-Q10). */
export function WorkItemPage({ reference }: { reference: string }) {
  // Every write reads both again.
  const [version, readAgain] = useReducer((before: number) => before + 1, 0);
  const params = { path: { reference } };
  const page = useLoaded(reference, (signal) => api.GET('/api/work-items/{reference}', { params, signal }), version);
  const actions = useLoaded(
    reference,
    (signal) => api.GET('/api/work-items/{reference}/actions', { params, signal }),
    version,
  );
  const shown = latest(page);
  const title = shown?.work_item.title ?? '';
  useTitle(`${reference} ${title}`.trim());
  const parts = shown === undefined ? 'nothing' : actions.status === 'loading' ? 'the work' : 'everything';
  // The browser looks for the entry of the address before the page has it, so it has to go there again: once the entry is
  // there, and once the actions above it are, which can wait for the Code Host. Somebody who writes already is there.
  useEffect(() => {
    if (parts !== 'nothing' && window.location.hash && !document.activeElement?.matches('input, textarea')) {
      window.location.replace(window.location.hash);
    }
  }, [parts]);
  return (
    <>
      <nav>
        <a href="/">All Work Items</a>
      </nav>
      <h1>
        <span className="reference">{reference}</span> {title}
      </h1>
      {page.status === 'loading' && <p role="status">Loading the Work Item…</p>}
      {page.status === 'failed' && (
        <LoadingFailed
          title={shown ? 'The page may be out of date' : 'The Work Item could not be loaded'}
          reason={page.reason}
          again={shown && readAgain}
        />
      )}
      {shown && (
        <>
          <Facts workItem={shown.work_item} />
          <Actions workItem={shown.work_item} timeline={shown.timeline} actions={actions} readAgain={readAgain} />
          <section aria-labelledby="description">
            <h2 id="description">Description</h2>
            {shown.description ? (
              <Markdown text={shown.description} />
            ) : (
              <p className="meaning">There is no description.</p>
            )}
          </section>
          {shown.plan_revisions.length > 0 && <PlanRevisions revisions={shown.plan_revisions} />}
          <ReviewForm
            reference={reference}
            commit={latest(actions)?.review_commit}
            unknown={latest(actions)?.review_unavailable}
            readAgain={readAgain}
          />
          <Timeline
            entries={shown.timeline}
            workItem={reference}
            steeringRefusal={shown.steering_refusal}
            onSent={readAgain}
          />
        </>
      )}
    </>
  );
}
