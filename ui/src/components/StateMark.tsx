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

type Look = { icon: LucideIcon; colour: string; name: string };

const quiet = 'text-muted-foreground';

/** Only what needs a person, went well, or works has a colour (RD-6). */
const looks: Partial<Record<WorkItemState, Omit<Look, 'name'>>> = {
  running: { icon: LoaderCircle, colour: 'text-primary' },
  waiting_for_input: { icon: CircleQuestionMark, colour: 'text-attention' },
  idle: { icon: Signpost, colour: 'text-attention' },
  human_handoff: { icon: TriangleAlert, colour: 'text-attention' },
  completed: { icon: CircleCheck, colour: 'text-success' },
};

/**
 * How the state of a Work Item looks, and what it is called. `answered` says that somebody answered what it waits for, so
 * that it needs nobody.
 */
export function lookOf(of: WorkItem, answered = false): Look {
  const name = states[of.state].label;
  if (of.merged) {
    return { icon: GitMerge, colour: quiet, name: needsNoAnswer(of) ? 'No answer needed' : name };
  }
  if (answered) {
    return { icon: Clock, colour: quiet, name: 'Question answered' };
  }
  if (of.stage_waits?.for === 'free_agent') {
    return { icon: Clock, colour: quiet, name };
  }
  return { icon: Circle, colour: quiet, ...looks[of.state], name };
}

/** The icon of a look, for where words beside it tell the state. */
export function StateIcon({ look: { icon: Icon, colour }, className }: { look: Look; className?: string }) {
  return <Icon className={cn('size-4.5 shrink-0', colour, className)} />;
}

/** The state of a Work Item, as an icon with words. */
export function StateMark({ of, className }: { of: WorkItem; className?: string }) {
  const look = lookOf(of);
  return (
    <span className={cn('inline-flex items-center gap-2 font-semibold', look.colour, className)}>
      <StateIcon look={look} />
      {look.name}
    </span>
  );
}
