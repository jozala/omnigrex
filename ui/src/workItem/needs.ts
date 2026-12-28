import type { TimelineEntry, WorkItemPage } from '../api/client.ts';
import { roundOf } from './runs.ts';

/**
 * What the page asks a person to do: answer a question round, resume the work, choose how it goes on, merge the Change
 * Proposal, or close the Work Item, which is all that is left once the Change Proposal was merged.
 */
export type Need = 'answer' | 'resume' | 'choose' | 'merge' | 'close';

const afterState: Partial<Record<WorkItemPage['work_item']['state'], Need>> = {
  idle: 'choose',
  human_handoff: 'resume',
};

export function needOf({ work_item: { state, merged }, timeline, after_merge }: WorkItemPage): Need | undefined {
  if (merged) {
    return state === 'waiting_for_input' || afterState[state] ? 'close' : undefined;
  }
  if (roundOf(timeline).open) {
    return 'answer';
  }
  return after_merge ? 'merge' : afterState[state];
}

/** The Human Handoff that the Work Item is in. */
export const handoffOf = ({ work_item, timeline }: WorkItemPage): TimelineEntry | undefined =>
  work_item.state === 'human_handoff' ? timeline.findLast(({ kind }) => kind === 'human_handoff') : undefined;
