import { type ReactNode, useEffect, useId, useRef } from 'react';

type Props = {
  title: string;
  /** What a screen reader says after the title, for a question that has no fields. */
  describedBy?: string;
  open: boolean;
  /** Called when it closes, also with Escape. */
  onClose: () => void;
  children: ReactNode;
};

/**
 * The dialog of the browser over the page, which keeps the focus and gives it back to what opened it, or to what a person
 * can do (`#actions`) when that is gone.
 */
export function Dialog({ title, describedBy, open, onClose, children }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    const shown = dialog.current;
    if (!open || !shown) {
      return;
    }
    shown.showModal();
    // A group of radio buttons has the focus where it is checked.
    shown.querySelector<HTMLElement>(':checked')?.focus();
    // It also goes with the form that it belongs to.
    return () => {
      shown.close();
      if (document.activeElement === document.body) {
        document.getElementById('actions')?.focus();
      }
    };
  }, [open]);
  return (
    <dialog
      ref={dialog}
      aria-labelledby={id}
      aria-describedby={describedBy}
      // Escape tells it at once, and the browser says only later that it is closed, when it may be open again.
      onCancel={onClose}
      onClose={() => !dialog.current?.open && onClose()}
      className="m-auto max-h-[calc(100dvh-2rem)] w-[min(38rem,calc(100vw-2rem))] overflow-y-auto rounded-lg border border-border bg-background p-4 text-foreground wrap-anywhere backdrop:bg-overlay md:p-6"
    >
      {open && (
        <div className="grid min-w-0 gap-4">
          <h2 id={id} className="text-base font-semibold">
            {title}
          </h2>
          {children}
        </div>
      )}
    </dialog>
  );
}
