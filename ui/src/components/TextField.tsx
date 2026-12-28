import { type ReactNode, type RefObject, useLayoutEffect, useRef } from 'react';
import { notBlank } from '../notBlank';

/** The look of a field with its label above it. */
export const labelLook = 'grid min-w-0 content-start gap-1.5 font-medium';

/** The look of a field for a text. A phone zooms in on one whose text is smaller than `text-base`. */
export const fieldLook =
  'min-h-11 w-full min-w-0 rounded-md border border-input bg-card px-3 py-2 text-base font-normal text-foreground md:pointer-fine:text-sm';

/** The field that has the focus as soon as it is there, with what is selected in it. */
let expected: { name: string; selection?: [number, number] } | undefined;

/** Gives the focus to the field called name once it is on the page. */
export function expectField(name: string): void {
  expected = { name };
}

type Props = {
  label: ReactNode;
  /** What tells the field from all others, so that a person writes on when it goes to another place on the page. */
  name?: string;
  value: string;
  onChange: (text: string) => void;
  rows?: number;
  required?: boolean;
  ref?: RefObject<HTMLTextAreaElement | null>;
};

/** A field for a text of several lines. A required one takes no blanks alone. */
export function TextField({ label, name, value, onChange, rows = 3, required = false, ref }: Props) {
  const own = useRef<HTMLTextAreaElement>(null);
  const field = ref ?? own;
  useLayoutEffect(() => {
    const element = field.current;
    if (!name || !element) {
      return;
    }
    if (expected?.name === name) {
      const { selection } = expected;
      expected = undefined;
      element.focus();
      if (selection) {
        element.setSelectionRange(...selection);
      }
    }
    return () => {
      if (document.activeElement === element) {
        expected = { name, selection: [element.selectionStart, element.selectionEnd] };
        // Its new place comes with the same update, or not at all.
        queueMicrotask(() => {
          expected = undefined;
        });
      }
    };
  }, [name, field]);
  // It may come to its place with only blanks in it.
  useLayoutEffect(() => {
    if (required && field.current) {
      notBlank({ target: field.current });
    }
  });
  return (
    <label className={labelLook}>
      {label}
      <textarea
        ref={field}
        rows={rows}
        required={required}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        className={`${fieldLook} resize-y`}
      />
    </label>
  );
}
