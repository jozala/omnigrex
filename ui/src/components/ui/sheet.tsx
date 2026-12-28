import { Dialog as SheetPrimitive } from '@base-ui/react/dialog';
import { X } from 'lucide-react';
import { cn } from '../cn';
import { Button } from './button';

export const Sheet = SheetPrimitive.Root;
export const SheetTrigger = SheetPrimitive.Trigger;

/** What slides in from the right over the page, with a button that closes it. */
export function SheetContent({ className, children, ...props }: SheetPrimitive.Popup.Props & { className?: string }) {
  return (
    <SheetPrimitive.Portal>
      <SheetPrimitive.Backdrop className="fixed inset-0 z-50 bg-overlay transition-opacity duration-150 data-ending-style:opacity-0 data-starting-style:opacity-0 motion-reduce:transition-none" />
      <SheetPrimitive.Popup
        className={cn(
          'fixed inset-y-0 right-0 z-50 flex w-72 max-w-[85%] flex-col overflow-y-auto border-l border-border bg-background text-foreground shadow-lg transition-transform duration-150 data-ending-style:translate-x-full data-starting-style:translate-x-full motion-reduce:transition-none',
          className,
        )}
        {...props}
      >
        {children}
        <SheetPrimitive.Close
          aria-label="Close"
          render={<Button variant="ghost" size="icon" className="absolute top-1.5 right-2" />}
        >
          <X />
        </SheetPrimitive.Close>
      </SheetPrimitive.Popup>
    </SheetPrimitive.Portal>
  );
}

export function SheetTitle({ className, ...props }: SheetPrimitive.Title.Props & { className?: string }) {
  return <SheetPrimitive.Title className={cn('text-base font-semibold', className)} {...props} />;
}
