import {
  Circle,
  CircleCheck,
  CircleQuestionMark,
  Clock,
  GitMerge,
  LoaderCircle,
  type LucideIcon,
  Signpost,
  TriangleAlert,
} from 'lucide-react';
import type { WorkItem, WorkItemState } from '../api/client';
import { needsNoAnswer } from '../facts';
import { states } from '../states';
import { cn } from './cn';

type Look = { icon: LucideIcon; colour: string };

const quiet = 'text-muted-foreground';

/** Only what needs a person, went well, or works has a colour (RD-6). */
const looks: Partial<Record<WorkItemState, Look>> = {
  running: { icon: LoaderCircle, colour: 'text-primary' },
  waiting_for_input: { icon: CircleQuestionMark, colour: 'text-attention' },
  idle: { icon: Signpost, colour: 'text-attention' },
  human_handoff: { icon: TriangleAlert, colour: 'text-attention' },
  completed: { icon: CircleCheck, colour: 'text-success' },
};

function lookOf({ state, merged, stage_waits }: WorkItem): Look {
  if (merged) {
    return { icon: GitMerge, colour: quiet };
  }
  if (stage_waits?.for === 'free_agent') {
    return { icon: Clock, colour: quiet };
  }
  return looks[state] ?? { icon: Circle, colour: quiet };
}

/** The words for the state of a Work Item. */
export const stateName = (of: WorkItem) => (needsNoAnswer(of) ? 'No answer needed' : states[of.state].label);

/** The icon of the state of a Work Item, for where words beside it tell the state. */
export function StateIcon({ of, className }: { of: WorkItem; className?: string }) {
  const { icon: Icon, colour } = lookOf(of);
  return <Icon className={cn('size-4.5 shrink-0', colour, className)} />;
}

/** The state of a Work Item, as an icon with words. */
export function StateMark({ of, className }: { of: WorkItem; className?: string }) {
  return (
    <span className={cn('inline-flex items-center gap-2 font-semibold', lookOf(of).colour, className)}>
      <StateIcon of={of} />
      {stateName(of)}
    </span>
  );
}
