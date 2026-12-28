import type { ReactNode } from 'react';
import type { TimelineEntry, WorkItem } from '../api/client';
import { type Look, lookOf, looks } from '../components/StateMark';
import { elapsed } from '../overview/elapsed';
import { Since } from './At';
import { currentOf, outcomeOf, type Run } from './runs';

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
    const words = outcomeOf(run);
    const duration = started && ended && elapsed(Date.parse(started), Date.parse(ended));
    return { look: lookOf(words), words, duration, current: false };
  };
}

function goingOn({ state, stage_waits }: WorkItem, timeline: TimelineEntry[]): Partial<Progress> & { look: Look } {
  if (state === 'waiting_for_input') {
    return timeline.some(({ open }) => open)
      ? // How long the Stage runs is not how long it waits for the person.
        { look: looks.waiting_for_input, words: 'waits for you', duration: undefined }
      : { look: looks.running, words: 'goes on with the answer' };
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
