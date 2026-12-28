import { ChevronLeft } from 'lucide-react';
import type { ReactNode } from 'react';
import { cn } from './cn';
import type { Look } from './OutcomeMark';

export type Step = {
  /** The ID of its entry in the timeline. */
  id: string;
  name: string;
  look: Look;
  duration?: ReactNode;
  /** How it went or goes. */
  words?: string;
  /** Whether the work is there now. */
  current: boolean;
};

/** The latest steps of the work, four or in a narrow place two, with a link to the ones before them (RD-8, RD-13). */
export function StageStrip({ steps }: { steps: Step[] }) {
  return (
    <div className="@container mt-2">
      <div className="flex flex-col gap-x-4 @2xl:flex-row @2xl:items-center">
        <Earlier steps={steps.slice(0, -2)} className="@2xl:hidden" />
        <Earlier steps={steps.slice(0, -4)} className="@max-2xl:hidden" />
        <ol aria-label="Stages so far" className="flex min-w-0 grow gap-1.5">
          {steps
            .slice(-4)
            .map(({ id, name, look: { icon: Icon, colour }, duration, words, current }, index, { length }) => (
              <li
                key={id}
                aria-current={current ? 'step' : undefined}
                className={cn(
                  'min-w-0 flex-1 border-t-3 border-input pt-2.5',
                  current && ['border-current', colour],
                  index < length - 2 && '@max-2xl:hidden',
                )}
              >
                <span className="flex items-start gap-1.5 font-semibold text-foreground">
                  <Icon className={cn('mt-[0.25em] size-[1em] shrink-0', colour)} />
                  <span className="min-w-0 wrap-anywhere">{name}</span>
                </span>{' '}
                <span className="block text-sm text-muted-foreground wrap-anywhere">
                  {duration}
                  {duration && words && ', '}
                  {words}
                </span>
              </li>
            ))}
        </ol>
      </div>
    </div>
  );
}

/** Leads to the last one of steps, which the strip leaves out. */
function Earlier({ steps, className }: { steps: Step[]; className: string }) {
  const last = steps.at(-1);
  return (
    last && (
      <a
        href={`#${last.id}`}
        className={cn(
          'inline-flex min-h-11 shrink-0 items-center gap-1 text-sm text-primary hover:underline',
          className,
        )}
      >
        <ChevronLeft className="size-4" />
        {steps.length} earlier
      </a>
    )
  );
}
