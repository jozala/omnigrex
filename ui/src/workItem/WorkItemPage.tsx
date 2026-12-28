import { useEffect, useReducer, useRef } from 'react';
import { api, type WorkItemPage as Page, type TimelineEntryKind } from '../api/client';
import { useCurrent } from '../live/useCurrent';
import { LoadingFailed } from '../Notice';
import { Description } from '../starting/Description';
import { MirroredTo, MirrorFailures } from '../starting/Mirroring';
import { StartWorkflow } from '../starting/StartWorkflow';
import { WorkItemUsage } from '../usage/WorkItemUsage';
import { type Loaded, latest, useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { Actions } from './Actions';
import { Facts } from './Facts';
import { PlanRevisions } from './PlanRevisions';
import { ReviewForm } from './ReviewForm';
import { Timeline } from './Timeline';

/**
 * One Work Item with all that was said and done about it (UI-Q7), and what a person can do with it (UI-Q10), such as start
 * a Workflow on it (UI-Q28).
 */
export function WorkItemPage({ reference }: { reference: string }) {
  // Every write reads all of it again.
  const [version, readAgain] = useReducer((before: number) => before + 1, 0);
  const params = { path: { reference } };
  const page = useCurrent(reference, (signal) => api.GET('/api/work-items/{reference}', { params, signal }), {
    of: reference,
    pause: 2000,
    version,
  });
  const shown = latest(page);
  const possible = usePossible(page, version);
  const actions = useLoaded(
    reference,
    (signal) => api.GET('/api/work-items/{reference}/actions', { params, signal }),
    possible,
  );
  const starts = useLoaded(
    reference,
    (signal) => api.GET('/api/work-items/{reference}/workflows', { params, signal }),
    possible,
  );
  const title = shown?.work_item.title ?? '';
  useTitle(`${reference} ${title}`.trim());
  const parts = shown === undefined ? 0 : 1 + [actions, starts].filter(({ status }) => status !== 'loading').length;
  // The browser looks for the entry of the address before the page has it, so it has to go there again: once the entry is
  // there, and once the actions and the Workflows above it are, which can wait for the Code Host.
  const arrived = useRef<{ scrolled: number; focused: Element | null }>(undefined);
  useEffect(() => {
    if (parts === 0 || !window.location.hash) {
      return;
    }
    // Somebody who scrolled or used something since is where they want to be.
    const { scrolled, focused } = arrived.current ?? { scrolled: window.scrollY, focused: document.activeElement };
    if (window.scrollY !== scrolled || document.activeElement !== focused) {
      return;
    }
    window.location.replace(window.location.hash);
    arrived.current = { scrolled: window.scrollY, focused: document.activeElement };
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
          <Facts workItem={shown.work_item} timeline={shown.timeline} afterMerge={shown.after_merge} />
          <MirrorFailures failures={shown.mirror_failures} />
          <Actions workItem={shown.work_item} timeline={shown.timeline} actions={actions} readAgain={readAgain} />
          <StartWorkflow reference={reference} starts={starts} readAgain={readAgain} />
          <Description page={shown} readAgain={readAgain} />
          {shown.mirror && <MirroredTo reference={reference} mirror={shown.mirror} readAgain={readAgain} />}
          {shown.plan_revisions.length > 0 && <PlanRevisions revisions={shown.plan_revisions} />}
          {shown.work_item.usage && <WorkItemUsage usage={shown.work_item.usage} stages={shown.stage_usage ?? []} />}
          <ReviewForm workItem={shown.work_item} actions={actions} readAgain={readAgain} />
          <Timeline
            entries={shown.timeline}
            workItem={reference}
            steeringRefusal={shown.steering_refusal}
            merged={shown.work_item.merged}
            onSent={readAgain}
          />
        </>
      )}
    </>
  );
}

/**
 * Counts up when what a person can do may have changed, which asks the Code Host: once page was read after a write, after
 * the tab was hidden, or with another standing. A message, new texts, or a tool of the agent change nothing of it.
 * In a hidden tab, and while the page cannot be read, it stays due until the page is read for somebody who sees it.
 */
function usePossible(page: Loaded<Page>, version: number): number {
  const [possible, changed] = useReducer((before: number) => before + 1, 0);
  const known = useRef<{ version: number; stands?: string }>(undefined);
  const due = useRef(false);
  useEffect(() => {
    const hide = () => {
      due.current ||= document.visibilityState === 'hidden';
    };
    // The tab may have been opened in the background.
    hide();
    document.addEventListener('visibilitychange', hide);
    return () => document.removeEventListener('visibilitychange', hide);
  }, []);
  // biome-ignore lint/correctness/useExhaustiveDependencies: a write counts only once the page was read after it, which makes another page.
  useEffect(() => {
    // What could not be read anew tells nothing, and what a person can do can hardly be read then, too.
    if (page.status === 'loading' || (page.status === 'loaded' && page.outdated)) {
      return;
    }
    const stands = standing(latest(page));
    const before = known.current;
    known.current = { version, stands };
    // The first read goes beside that of the page.
    if (before === undefined) {
      return;
    }
    due.current ||= before.version !== version || before.stands !== stands;
    if (due.current && document.visibilityState !== 'hidden') {
      due.current = false;
      changed();
    }
  }, [page]);
  return possible;
}

/** The entries that change nothing of what a person can do, or only with the state of the Work Item. */
const saying: TimelineEntryKind[] = [
  'message',
  'answer',
  'amendment',
  'steering',
  'question_round',
  'outcome',
  'stage_output',
  'refusal',
];

/**
 * What the page shows of that on which the things that a person can do depend. The same Stage may run again in the same
 * state, and then have no more runs left, so every run counts, and every Review or action, which may have queued one.
 */
function standing(page?: Page): string | undefined {
  return (
    page &&
    JSON.stringify([
      page.work_item.state,
      page.work_item.active_stage,
      page.after_merge,
      page.work_item.merged,
      page.timeline.filter(({ kind }) => !saying.includes(kind)).length,
    ])
  );
}
