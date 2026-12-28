import { type ChangeEvent, type RefObject, useLayoutEffect } from 'react';

type Field = HTMLInputElement | HTMLTextAreaElement;

/** Tells the browser that a required field with only spaces is empty, so that it asks for more before it sends the form. */
export function notBlank({ target }: Pick<ChangeEvent<Field>, 'target'>): void {
  target.setCustomValidity(target.value !== '' && target.value.trim() === '' ? 'Write more than spaces.' : '');
}

/** notBlank for a required field that comes to the page with a text, which may be only spaces. */
export function useNotBlank(field: RefObject<Field | null>, required = true): void {
  useLayoutEffect(() => {
    if (required && field.current) {
      notBlank({ target: field.current });
    }
  });
}
