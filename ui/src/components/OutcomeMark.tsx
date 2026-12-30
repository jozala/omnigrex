import { CircleCheck, CircleDot, type LucideIcon, TriangleAlert } from 'lucide-react';
import { cn } from './cn';
import { outcomeTone } from './outcomeTone.ts';

export type Look = { icon: LucideIcon; colour: string };

export const neutral: Look = { icon: CircleDot, colour: 'text-muted-foreground' };

const good: Look = { icon: CircleCheck, colour: 'text-success' };

const looks = {
  neutral,
  success: good,
  attention: { icon: TriangleAlert, colour: 'text-attention' },
};

/** How an outcome kind looks, independently of its Workflow's chosen name. */
export const outcomeLook = (kind?: string): Look => looks[outcomeTone(kind)];

/** Words with the icon of their look. */
export function Mark({ look: { icon: Icon, colour }, children }: { look: Look; children: string }) {
  return (
    <span className={cn('inline-flex min-w-0 items-baseline gap-1.5 font-medium', colour)}>
      <Icon className="mt-[0.2em] size-[1.1em] shrink-0 self-start" />
      <span className="min-w-0 wrap-anywhere">{children}</span>
    </span>
  );
}
