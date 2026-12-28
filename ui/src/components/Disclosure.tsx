import { ChevronRight } from 'lucide-react';
import { type ReactNode, useId } from 'react';
import { cn } from './cn';

type Props = {
  /** What it is about, which a screen reader says alone. */
  name: ReactNode;
  /** The beginning of the contents, which stands there while they are closed. */
  preview?: ReactNode;
  /** Whether the preview stands beside the name, and not below it. */
  inline?: boolean;
  /** Whether it stands on the page itself, and not in a box. */
  bare?: boolean;
  open: boolean;
  onOpen: (open: boolean) => void;
  children: ReactNode;
};

/** Contents of which only the name, and maybe the beginning, are there until a person opens them. */
export function Disclosure({ name, preview, inline = false, bare = false, open, onOpen, children }: Props) {
  const id = useId();
  return (
    <details open={open} onToggle={({ currentTarget }) => currentTarget.open !== open && onOpen(currentTarget.open)}>
      <summary
        aria-labelledby={id}
        className={cn(
          'flex min-h-11 cursor-pointer list-none gap-2.5 py-3 [&::-webkit-details-marker]:hidden',
          bare ? 'w-fit' : 'px-4',
        )}
      >
        <ChevronRight
          className={cn(
            'mt-1 size-3.5 shrink-0 transition-transform motion-reduce:transition-none',
            open && 'rotate-90',
          )}
        />
        <div className={cn('flex min-w-0 grow gap-x-2.5', inline ? 'items-baseline' : 'flex-col gap-y-0.5')}>
          <div id={id} className={inline ? 'shrink-0' : 'min-w-0'}>
            {name}
          </div>
          {preview && !open && (
            <div className={cn('min-w-0 text-muted-foreground', inline ? 'truncate' : 'line-clamp-2 wrap-anywhere')}>
              {preview}
            </div>
          )}
        </div>
      </summary>
      {open && <div className={cn('grid min-w-0 gap-3', !bare && 'pr-4 pb-4 pl-10')}>{children}</div>}
    </details>
  );
}
