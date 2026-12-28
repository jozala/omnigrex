import { type RefObject, useLayoutEffect } from 'react';

/** Tells the browser that a required field with only spaces is empty, so that it asks for more before it sends the form. */
export function useNotBlank(field: RefObject<HTMLInputElement | HTMLTextAreaElement | null>, required = true): void {
  useLayoutEffect(() => {
    if (required && field.current) {
      const { value } = field.current;
      field.current.setCustomValidity(value !== '' && value.trim() === '' ? 'Write more than spaces.' : '');
    }
  });
}
