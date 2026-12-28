import type { LucideIcon } from 'lucide-react';
import type { ReactNode } from 'react';
import { cn } from '../components/cn';

/** What every entry of the timeline is, below the one before it. The address can name it. */
export const entryLook =
  'min-w-0 border-0 border-solid border-border not-last:border-b target:outline-2 target:-outline-offset-2 target:outline-ring';

type Props = { id: string; icon: LucideIcon; colour?: string; children: ReactNode };

/** An entry of the timeline with its icon. */
export function Entry({ id, icon: Icon, colour = 'text-muted-foreground', children }: Props) {
  return (
    <article id={id} className={entryLook}>
      <div className="flex gap-2.5 px-4 py-3">
        <Icon className={cn('mt-1 size-3.5 shrink-0', colour)} />
        <div className="grid min-w-0 grow gap-2 wrap-anywhere">{children}</div>
      </div>
    </article>
  );
}

/** What an entry is about, with when it happened beside it. */
export function EntryLine({ children, beside }: { children: ReactNode; beside: ReactNode }) {
  return (
    <div className="flex flex-wrap justify-between gap-x-4">
      {children}
      <span className="flex flex-wrap gap-x-3 text-sm text-muted-foreground">{beside}</span>
    </div>
  );
}
