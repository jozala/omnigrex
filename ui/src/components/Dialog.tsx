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

/** The dialog of the browser over the page, which keeps the focus and gives it back to what opened it. */
export function Dialog({ title, describedBy, open, onClose, children }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    if (!open) {
      dialog.current?.close();
      return;
    }
    dialog.current?.showModal();
    // A group of radio buttons has the focus where it is checked.
    dialog.current?.querySelector<HTMLElement>(':checked')?.focus();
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
