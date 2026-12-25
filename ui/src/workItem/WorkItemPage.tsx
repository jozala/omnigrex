import { useEffect, useReducer } from 'react';
import { api } from '../api/client';
import { LoadingFailed } from '../Notice';
import { Description } from '../starting/Description';
import { MirroredTo, MirrorFailures } from '../starting/Mirroring';
import { StartWorkflow } from '../starting/StartWorkflow';
import { latest, useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { Facts } from './Facts';
import { PlanRevisions } from './PlanRevisions';
import { Timeline } from './Timeline';

/** One Work Item with all that was said and done about it (UI-Q7), and how a person starts work on it (UI-Q28). */
export function WorkItemPage({ reference }: { reference: string }) {
  // Every write reads both again.
  const [version, readAgain] = useReducer((before: number) => before + 1, 0);
  const params = { path: { reference } };
  const page = useLoaded(reference, (signal) => api.GET('/api/work-items/{reference}', { params, signal }), version);
  const starts = useLoaded(
    reference,
    (signal) => api.GET('/api/work-items/{reference}/workflows', { params, signal }),
    version,
  );
  const shown = latest(page);
  const title = shown?.work_item.title ?? '';
  useTitle(`${reference} ${title}`.trim());
  const loaded = shown !== undefined && starts.status !== 'loading';
  // The browser looks for the entry of the address before the page has it and what is above it, so it has to go there again.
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
      {page.status === 'failed' && (
        <LoadingFailed
          title={shown ? 'The page may be out of date' : 'The Work Item could not be loaded'}
          reason={page.reason}
          again={shown && readAgain}
        />
      )}
      {shown && (
        <>
          <MirrorFailures failures={shown.mirror_failures} />
          <Facts workItem={shown.work_item} />
          <StartWorkflow reference={reference} starts={starts} readAgain={readAgain} />
          <Description page={shown} readAgain={readAgain} />
          {shown.mirror && <MirroredTo reference={reference} mirror={shown.mirror} readAgain={readAgain} />}
          {shown.plan_revisions.length > 0 && <PlanRevisions revisions={shown.plan_revisions} />}
          <Timeline entries={shown.timeline} />
        </>
      )}
    </>
  );
}
