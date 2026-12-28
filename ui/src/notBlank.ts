import type { ChangeEvent } from 'react';

type Field = HTMLInputElement | HTMLTextAreaElement;

/** Tells the browser that a required field with only spaces is empty, so that it asks for more before it sends the form. */
export function notBlank({ target }: Pick<ChangeEvent<Field>, 'target'>): void {
  target.setCustomValidity(target.value !== '' && target.value.trim() === '' ? 'Write more than spaces.' : '');
}
