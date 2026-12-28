import { CircleCheck, CircleDot, type LucideIcon, TriangleAlert } from 'lucide-react';
import type { TimelineEntry } from '../api/client';
import { cn } from './cn';

export type Look = { icon: LucideIcon; colour: string };

export const neutral: Look = { icon: CircleDot, colour: 'text-muted-foreground' };

/** The outcomes that only a Stage without an agent has, whose names Omnigrex defines, and that are what it was there for. */
const reached = ['passed', 'merged', 'published'];

/**
 * How the outcome of a Stage looks. A Workflow names the outcomes of its agents, and may want one with any name, so only
 * those that Omnigrex decided itself look good. `blocked` needs a person.
 */
export function outcomeLook(declared?: Pick<TimelineEntry, 'outcome' | 'author'>): Look {
  const { outcome = '', author } = declared ?? {};
  if (outcome === 'blocked') {
    return { icon: TriangleAlert, colour: 'text-attention' };
  }
  return author?.kind === 'omnigrex' && reached.includes(outcome)
    ? { icon: CircleCheck, colour: 'text-success' }
    : neutral;
}

/** Words with the icon of their look. */
export function Mark({ look: { icon: Icon, colour }, children }: { look: Look; children: string }) {
  return (
    <span className={cn('inline-flex min-w-0 items-baseline gap-1.5 font-medium', colour)}>
      <Icon className="mt-[0.2em] size-[1.1em] shrink-0 self-start" />
      <span className="min-w-0 wrap-anywhere">{children}</span>
    </span>
  );
}
