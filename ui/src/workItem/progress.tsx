import type { ReactNode } from 'react';
import type { TimelineEntry, WorkItem } from '../api/client';
import { type Look, outcomeLook } from '../components/OutcomeMark';
import type { Step } from '../components/StageStrip';
import { looks } from '../components/StateMark';
import { elapsed } from '../overview/elapsed';
import { Since } from './At';
import { currentOf, isActive, type Run, resultOf, roundOf } from './runs';

/** How a run of a Stage went, or how the current one goes, and how long. */
export type Progress = { look: Look; words?: string; duration?: ReactNode; current: boolean };

/** Tells the Progress of each of runs, which are all those of workItem. */
export function progressOf(workItem: WorkItem, timeline: TimelineEntry[], runs: Run[]): (run: Run) => Progress {
  const current = currentOf(runs, workItem);
  return (run) => {
    const { started, ended } = run;
    if (run === current) {
      return { duration: started && <Since at={started} />, ...goingOn(workItem, timeline), current: true };
    }
    const result = resultOf(run);
    const duration = started && ended && elapsed(Date.parse(started), Date.parse(ended));
    return { look: outcomeLook(result), words: result?.outcome ?? (ended && 'no outcome'), duration, current: false };
  };
}

/** The step of the active Stage of a Work Item while no run in the timeline goes on, such as when none has started yet. */
export function activeStep(workItem: WorkItem, timeline: TimelineEntry[], runs: Run[]): Step | undefined {
  const { active_stage: stage, state, stage_waits: waits } = workItem;
  if (!stage || !isActive(workItem) || currentOf(runs, workItem)) {
    return undefined;
  }
  return {
    id: 'active-stage',
    name: stage,
    duration: waits?.since && <Since at={waits.since} />,
    ...goingOn(workItem, timeline),
    ...(state === 'running' && !waits && { words: 'runs or is queued' }),
    current: true,
  };
}

function goingOn({ state, stage_waits }: WorkItem, timeline: TimelineEntry[]): Partial<Progress> & { look: Look } {
  if (state === 'waiting_for_input') {
    const { open, answered } = roundOf(timeline);
    return answered && !open
      ? { look: looks.running, words: 'goes on with the answer' }
      : // How long the Stage runs is not how long it waits for the person.
        { look: looks.waiting_for_input, words: open ? 'waits for you' : 'waits for an answer', duration: undefined };
  }
  switch (stage_waits?.for) {
    case 'checks':
      return { look: looks.running, words: 'waits for CI' };
    case 'free_agent':
      return { look: { ...looks.running, colour: 'text-muted-foreground' }, words: 'waits for a free agent' };
    default:
      return { look: looks.running, words: 'running' };
  }
}
