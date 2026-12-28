import type { ReactNode } from 'react';
import type { WorkItemPage } from '../api/client';
import { textLink } from '../components/links';
import { StageStrip, type Step } from '../components/StageStrip';
import { lookOf, StateMark } from '../components/StateMark';
import { needsNoAnswer } from '../facts';
import { Activity } from '../live/Activity';
import { useRunningTurns } from '../live/useCurrent';
import { states } from '../states';
import { At, Since } from './At';
import { onceMergedAdvice } from './Facts';
import { handoffOf, needOf } from './needs';
import { activeStep, progressOf } from './progress';
import { currentOf, outcomeOf, type Run, roundOf } from './runs';

type Props = { page: WorkItemPage; runs: Run[] };

/** Where the Work Item stands: its state, one sentence about what goes on or happened, and the Stages so far. */
export function Standing({ page, runs }: Props) {
  const { work_item: workItem, timeline } = page;
  const turns = useRunningTurns()(workItem.reference);
  const progress = progressOf(workItem, timeline, runs);
  const steps: Step[] = runs.map((run) => ({ id: run.id, name: run.stage, ...progress(run) }));
  const active = activeStep(workItem, timeline, runs);
  if (active) {
    steps.push(active);
  }
  const handoff = handoffOf(page);
  if (handoff) {
    // After the merge no agent goes on, whatever a person does.
    const waits = !workItem.merged;
    steps.push({
      id: 'human-handoff',
      name: states.human_handoff.label,
      look: lookOf(workItem),
      duration: waits && <Since at={handoff.at} />,
      words: waits ? 'waits for you' : 'stopped',
      current: waits,
    });
  }
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-muted-foreground">
        <StateMark of={workItem} answered={roundOf(timeline).answered} />
        <p className="min-w-0 wrap-anywhere">{sentence(page, runs)}</p>
        <Activity turns={turns} stage={workItem.active_stage} />
      </div>
      {/* The panel says it where a person has to act. */}
      {workItem.merged && !needOf(page) && <p className="text-muted-foreground">{onceMergedAdvice(workItem.state)}</p>}
      {steps.length > 0 && <StageStrip steps={steps} />}
    </>
  );
}

/** What goes on, or what happened when a person has to act. Only while nobody has to, it says so (RD-14). */
function sentence(page: WorkItemPage, runs: Run[]): ReactNode {
  const { work_item: workItem, timeline } = page;
  const { state, merged } = workItem;
  const last = runs.at(-1);
  const handoff = handoffOf(page);
  const { open: round, answered } = roundOf(timeline);
  switch (state) {
    case 'running':
      return <>{goingOn(page, runs)}. Nothing needs you now.</>;
    case 'waiting_for_input':
      if (needsNoAnswer(workItem)) {
        return 'An agent asked a question, but an answer does not continue its work any more.';
      }
      if (!round) {
        return answered
          ? 'The agent has its answer and goes on. Nothing needs you now.'
          : 'An agent waits for an answer.';
      }
      return (
        <>
          {round.author ? `The ${round.author.name}` : 'An agent'} waits for your answer, <Since at={round.at} />.{' '}
          <a href="#actions" className={textLink}>
            Answer {round.reference}
          </a>
        </>
      );
    case 'idle':
      if (merged) {
        return 'Nothing runs or is queued.';
      }
      if (!last?.ended) {
        return states.idle.meaning;
      }
      return (
        <>
          The Stage {last.stage} ended{outcomeOf(last) && ` with ${outcomeOf(last)}`} <Since at={last.ended} /> ago.{' '}
          {states.idle.meaning}
        </>
      );
    case 'human_handoff':
      if (merged) {
        return 'The work stopped, but resuming it does not continue it any more.';
      }
      return handoff ? (
        <>
          Waits for a person since <At time={handoff.at} />, <Since at={handoff.at} />.
        </>
      ) : (
        states.human_handoff.meaning
      );
    default:
      return states[state].meaning;
  }
}

/** What the active Stage does or waits for, and how long, as far as that is known. */
function goingOn({ work_item: workItem }: WorkItemPage, runs: Run[]) {
  const { active_stage: stage, stage_waits: waits } = workItem;
  if (waits) {
    return (
      <>
        Waiting for {waits.for === 'checks' ? 'CI' : 'a free agent'}
        {waits.since && (
          <>
            , <Since at={waits.since} />
          </>
        )}
      </>
    );
  }
  const run = currentOf(runs, workItem);
  if (!run && !stage) {
    return 'The work is being completed';
  }
  return run?.started ? (
    <>
      The Stage {run.stage} runs, <Since at={run.started} />
    </>
  ) : (
    `The Stage ${stage ?? run?.stage} runs or is queued`
  );
}
