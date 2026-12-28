import { useEffect, useMemo, useReducer, useRef, useState } from 'react';
import { api, type WorkItemPage as Page, type TimelineEntryKind } from '../api/client';
import { finger } from '../components/links';
import { Decided } from '../Decided';
import { useCurrent } from '../live/useCurrent';
import { LoadingFailed } from '../Notice';
import { Description } from '../starting/Description';
import { MirroredTo, MirrorFailures } from '../starting/Mirroring';
import { StartWorkflow, useStart } from '../starting/StartWorkflow';
import { WorkItemUsage } from '../usage/WorkItemUsage';
import { type Answer, type Loaded, latest, useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import type { Decision } from '../writes';
import { Facts } from './Facts';
import { NeedsYou, reviewMovesOn } from './NeedsYou';
import { needOf } from './needs';
import { PlanRevisions } from './PlanRevisions';
import { ReviewDialog } from './ReviewDialog';
import { attemptsOf, runsOf } from './runs';
import { LateAnswers, SideActions } from './SideActions';
import { Standing } from './Standing';
import { Timeline } from './Timeline';
import { type Place, useActing } from './useActing';
import { useAnswers } from './useAnswers';
import { useReview } from './useReview';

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
  const stands = standing(shown);
  const [first, setFirst] = useState(stands);
  if (first === undefined && stands !== undefined) {
    setFirst(stands);
  }
  const listed = useLoaded(
    reference,
    (signal) => readAt(stands, api.GET('/api/work-items/{reference}/actions', { params, signal })),
    possible,
  );
  const starts = useLoaded(
    reference,
    (signal) => readAt(stands, api.GET('/api/work-items/{reference}/workflows', { params, signal })),
    possible,
  );
  // The first read goes beside that of the page.
  const isOld = (last?: { stands?: string }) => last !== undefined && (last.stands ?? first) !== stands;
  const old = isOld(latest(listed));
  // While it is read again, all keeps its place, and nobody sees what was so before. When that fails, it goes.
  const actions = old && listed.status === 'failed' ? { ...listed, last: undefined } : listed;
  const title = shown?.work_item.title ?? '';
  useTitle(`${reference} ${title}`.trim());
  const parts = shown === undefined ? 0 : 1 + [listed, starts].filter(({ status }) => status !== 'loading').length;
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
  const timeline = shown?.timeline;
  const attempts = useMemo(() => attemptsOf(timeline ?? []), [timeline]);
  const runs = runsOf(attempts);

  // What a person can do goes from the panel to the side column and back when the page updates, so what they wrote, and
  // what became of it, is here.
  const acting = useActing(shown, listed, old, readAgain);
  const answering = useAnswers(reference, readAgain);
  const review = useReview(shown?.work_item, listed, old, readAgain);
  const starting = useStart(reference, readAgain);
  const need = shown && needOf(shown);
  // While the actions are old, a Review stays where it was offered, since they cannot tell its place in another state.
  const moves = reviewMovesOn(need, acting, review);
  const [moved, setMoved] = useState(moves);
  if (!old && moved !== moves) {
    setMoved(moves);
  }
  const reviews = need === 'choose' && (old ? moved : moves);
  // One that was closed before a Workflow was started has none, whatever its state is.
  const startsIn: Place = shown?.work_item.state === 'not_started' || !shown?.work_item.workflow ? 'main' : 'column';
  /** What became of what the person did in place. It stays there when what they used goes. */
  const became = (writes: { place: Place; sending: boolean; decision?: Decision }, place: Place) =>
    writes.place === place && (
      <Decided sending={writes.sending} decision={writes.decision} workItem={shown?.work_item} />
    );
  const reviewed = {
    ...review,
    sending: review.sending && !review.open,
    decision: review.open ? undefined : review.decision,
  };
  return (
    <div
      data-reading={acting.reading || undefined}
      className="redesigned @container/page grid min-w-0 gap-8 text-base md:px-6 md:py-2 md:text-sm"
    >
      <header className="grid min-w-0 gap-2">
        <nav aria-label="Breadcrumb" className="text-sm text-muted-foreground">
          <a href="/" className={`${finger} text-muted-foreground underline`}>
            Home
          </a>{' '}
          / {reference}
        </nav>
        <h1 className="text-xl leading-snug font-bold text-balance md:text-2xl">{title || reference}</h1>
        {page.status === 'loading' && <p role="status">Loading the Work Item…</p>}
        {shown && <Standing page={shown} runs={runs} />}
      </header>
      {page.status === 'failed' && (
        <LoadingFailed
          title={shown ? 'The page may be out of date' : 'The Work Item could not be loaded'}
          reason={page.reason}
          again={shown && readAgain}
        />
      )}
      {shown && <ReviewDialog workItem={shown.work_item} actions={listed} review={review} readAgain={readAgain} />}
      {shown && (
        <div className="grid min-w-0 gap-x-12 gap-y-8 @4xl/page:grid-cols-[minmax(0,1fr)_16rem]">
          <div className="grid min-w-0 content-start gap-8">
            <MirrorFailures failures={shown.mirror_failures} />
            <div className="grid min-w-0 gap-4 empty:hidden">
              {need && (
                <NeedsYou
                  need={need}
                  page={shown}
                  runs={runs}
                  actions={actions}
                  acting={acting}
                  answering={answering}
                  review={review}
                  reviews={reviews}
                  readAgain={readAgain}
                />
              )}
              {startsIn === 'main' && (
                <StartWorkflow
                  workItem={shown.work_item}
                  starts={starts}
                  old={isOld(latest(starts))}
                  starting={starting}
                  place="main"
                  readAgain={readAgain}
                />
              )}
              {became(acting, 'main')}
              {became(answering, 'main')}
              {became(reviewed, 'main')}
              {became(starting, 'main')}
            </div>
            <Description page={shown} readAgain={readAgain} />
            <Timeline
              entries={shown.timeline}
              attempts={attempts}
              workItem={shown.work_item}
              steeringRefusal={shown.steering_refusal}
              onSent={readAgain}
            />
          </div>
          <aside aria-labelledby="details" className="@container grid min-w-0 content-start gap-5">
            <h2 id="details" className="text-base font-semibold @4xl/page:sr-only">
              Details
            </h2>
            <Facts workItem={shown.work_item} />
            {shown.mirror && <MirroredTo reference={reference} mirror={shown.mirror} readAgain={readAgain} />}
            {shown.plan_revisions.length > 0 && <PlanRevisions revisions={shown.plan_revisions} />}
            {shown.work_item.usage && <WorkItemUsage usage={shown.work_item.usage} stages={shown.stage_usage ?? []} />}
            <LateAnswers page={shown} need={need} answering={answering} />
            {became(answering, 'column')}
            <SideActions
              page={shown}
              need={need}
              actions={actions}
              acting={acting}
              review={review}
              reviews={reviews}
              readAgain={readAgain}
            />
            {became(acting, 'column')}
            {became(reviewed, 'column')}
            {startsIn === 'column' && (
              <StartWorkflow
                workItem={shown.work_item}
                starts={starts}
                old={isOld(latest(starts))}
                starting={starting}
                place="column"
                readAgain={readAgain}
              />
            )}
            {became(starting, 'column')}
          </aside>
        </div>
      )}
    </div>
  );
}

/** What answer has, with the standing of the page when it was asked for. */
async function readAt<Data extends object>(stands: string | undefined, answer: Promise<Answer<Data>>) {
  const { data, ...rest } = await answer;
  return { ...rest, data: data && { ...data, stands } };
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
    // What could not be read anew tells nothing, and what a person can do can hardly be read then, too. After a first read
    // that failed, any later one counts.
    if (page.status === 'loading' || (page.status === 'loaded' ? page.outdated : page.last)) {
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
