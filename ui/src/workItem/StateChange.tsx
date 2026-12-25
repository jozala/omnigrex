import type { TimelineEntry, TimelineEntryKind } from '../api/client';
import { At } from './At';

const changes: Partial<Record<TimelineEntryKind, string>> = {
  attempt_started: 'started',
  attempt_completed: 'completed',
  attempt_cancelled: 'cancelled',
  stage_started: 'started',
  stage_ended: 'ended',
  stage_dropped: 'did not start, because the Change Proposal had a new commit by then',
  stage_not_started: 'did not start, because the work ended or stopped before its turn',
};

/** The start or the end of an Attempt or a Stage, or a Stage that did not start, on one quiet line. */
export function StateChange({ entry }: { entry: TimelineEntry }) {
  return (
    <article className="state-change">
      <p>
        {entry.stage ? `Stage ${entry.stage}` : `Attempt ${entry.attempt}`} {changes[entry.kind]}
      </p>
      <At time={entry.at} />
    </article>
  );
}
