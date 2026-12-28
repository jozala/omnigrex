import { Ban, CircleCheck, type LucideIcon } from 'lucide-react';
import type { TimelineEntry, TimelineEntryKind } from '../api/client';
import { At } from './At';
import { Entry, EntryLine } from './Entry';

const notStarted = [Ban, 'text-muted-foreground'] as const;

type Change = [string, LucideIcon, string];

/** What happened, with its icon and its colour. The timeline tells the start of an Attempt and the runs of the Stages itself. */
export const changes: Partial<Record<TimelineEntryKind, Change>> = {
  attempt_completed: ['completed', CircleCheck, 'text-success'],
  attempt_cancelled: ['cancelled', ...notStarted],
  stage_dropped: ['did not start, because the Change Proposal had a new commit by then', ...notStarted],
  stage_not_started: ['did not start, because the work ended or stopped before its turn', ...notStarted],
};

/** The end of an Attempt, or a Stage that did not start, on one quiet line. */
export function StateChange({ id, entry, change }: { id: string; entry: TimelineEntry; change: Change }) {
  const [what, icon, colour] = change;
  return (
    <Entry id={id} icon={icon} colour={colour}>
      <EntryLine beside={<At time={entry.at} />}>
        <p className="min-w-0 text-muted-foreground">
          {entry.stage ? `Stage ${entry.stage}` : `Attempt ${entry.attempt}`} {what}
        </p>
      </EntryLine>
    </Entry>
  );
}
