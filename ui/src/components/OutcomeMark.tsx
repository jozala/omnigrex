import { CircleCheck, CircleDot, type LucideIcon, TriangleAlert } from 'lucide-react';
import { cn } from './cn';

export type Look = { icon: LucideIcon; colour: string };

export const neutral: Look = { icon: CircleDot, colour: 'text-muted-foreground' };

const good: Look = { icon: CircleCheck, colour: 'text-success' };

/**
 * The outcomes with a look of their own. A Workflow gives its outcomes any names, but these say the same in each: a
 * success, or that a person is needed. It may want any other one, also `failed`, such as of tests that nothing fulfills yet.
 */
const outcomes: Record<string, Look> = {
  published: good,
  approved: good,
  passed: good,
  merged: good,
  blocked: { icon: TriangleAlert, colour: 'text-attention' },
};

/** How the outcome of a Stage looks. A Stage can also end without one. */
export const outcomeLook = (outcome = ''): Look =>
  Object.hasOwn(outcomes, outcome) ? (outcomes[outcome] as Look) : neutral;

/** Words with the icon of their look. */
export function Mark({ look: { icon: Icon, colour }, children }: { look: Look; children: string }) {
  return (
    <span className={cn('inline-flex min-w-0 items-baseline gap-1.5 font-medium', colour)}>
      <Icon className="mt-[0.2em] size-[1.1em] shrink-0 self-start" />
      <span className="min-w-0 wrap-anywhere">{children}</span>
    </span>
  );
}
