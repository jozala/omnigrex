import type { TimelineEntry, TimelineEntryKind } from '../api/client';
import { At } from './At';

const changes: Partial<Record<TimelineEntryKind, string>> = {
  attempt_started: 'started',
  attempt_completed: 'completed',
  attempt_cancelled: 'cancelled',
  stage_started: 'started',
  stage_ended: 'ended',
};

/** The start or the end of an Attempt or a Stage, on one quiet line. */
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
