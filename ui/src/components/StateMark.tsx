import {
  Ban,
  CircleCheck,
  CircleDashed,
  CircleDot,
  CirclePause,
  CircleQuestionMark,
  LoaderCircle,
  type LucideIcon,
  Moon,
  TriangleAlert,
} from 'lucide-react';
import type { WorkItem, WorkItemState } from '../api/client';
import { needsNoAnswer } from '../facts';
import { states } from '../overview/filters';
import { cn } from './cn';

export type Look = { icon: LucideIcon; colour: string };

const attention = 'text-attention';
const quiet = 'text-muted-foreground';
const good: Look = { icon: CircleCheck, colour: 'text-success' };
const bad: Look = { icon: TriangleAlert, colour: attention };

export const looks: Record<WorkItemState, Look> = {
  running: { icon: LoaderCircle, colour: 'text-primary' },
  waiting_for_input: { icon: CircleQuestionMark, colour: attention },
  idle: { icon: CirclePause, colour: attention },
  human_handoff: bad,
  completed: good,
  cancelled: { icon: Ban, colour: quiet },
  closed: { icon: CircleCheck, colour: quiet },
  dormant: { icon: Moon, colour: quiet },
  not_started: { icon: CircleDashed, colour: quiet },
};

/** A Workflow gives its outcomes any names, so only the ones that the shipped Workflows use have a look of their own. */
const outcomes: Record<string, Look> = {
  passed: good,
  approved: good,
  accepted: good,
  published: good,
  merged: good,
  planned: good,
  designed: good,
  blocked: bad,
  failed: bad,
  timed_out: bad,
};

/** How the outcome of a Stage looks. A Stage can also end without one. */
export const lookOf = (outcome = ''): Look =>
  Object.hasOwn(outcomes, outcome) ? (outcomes[outcome] as Look) : { icon: CircleDot, colour: quiet };

/** Words with the icon of their look. */
export function Mark({ look: { icon: Icon, colour }, children }: { look: Look; children: string }) {
  return (
    <span className={cn('inline-flex min-w-0 items-baseline gap-1.5 font-medium', colour)}>
      <Icon className="mt-[0.2em] size-[1.1em] shrink-0 self-start" />
      <span className="min-w-0 wrap-anywhere">{children}</span>
    </span>
  );
}

/** The state of a Work Item. */
export function StateMark({ of }: { of: Pick<WorkItem, 'state' | 'merged'> }) {
  return needsNoAnswer(of) ? (
    <Mark look={lookOf()}>No answer needed</Mark>
  ) : (
    <Mark look={looks[of.state]}>{states[of.state].label}</Mark>
  );
}
