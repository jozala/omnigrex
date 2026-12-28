import { ChevronDown } from 'lucide-react';
import type { ComponentProps } from 'react';
import { cn } from '../cn';

/** The select of the browser with the look of the other controls. `className` is for the box around it. */
export function NativeSelect({ className, ...props }: ComponentProps<'select'>) {
  return (
    <div className={cn('relative w-fit', className)}>
      {/* A phone zooms in on a field whose text is smaller than `text-base`. */}
      <select
        className="min-h-11 w-full cursor-pointer appearance-none truncate rounded-md border border-input bg-card py-0 pr-8 pl-3 text-base font-normal text-foreground hover:bg-accent disabled:cursor-not-allowed disabled:bg-accent disabled:text-muted-foreground md:pointer-fine:min-h-9 md:pointer-fine:text-sm"
        {...props}
      />
      <ChevronDown className="pointer-events-none absolute top-1/2 right-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
    </div>
  );
}
