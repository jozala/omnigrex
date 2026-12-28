import type { ComponentProps } from 'react';
import { cn } from './cn';

/** The checkbox of the browser with its label beside it. `className` is for the label. */
export function Checkbox({ className, children, ...props }: ComponentProps<'input'>) {
  return (
    <label
      className={cn(
        'flex min-h-11 w-fit cursor-pointer items-center gap-2 has-disabled:cursor-not-allowed has-disabled:text-muted-foreground md:pointer-fine:min-h-9',
        className,
      )}
    >
      <input type="checkbox" className="size-4 shrink-0 accent-primary" {...props} />
      {children}
    </label>
  );
}
