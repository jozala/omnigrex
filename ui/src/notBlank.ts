import type { ChangeEvent } from 'react';

/** Tells the browser that a required field with only spaces is empty, so that it asks for more before it sends the form. */
export function notBlank({ target }: ChangeEvent<HTMLInputElement | HTMLTextAreaElement>): void {
  target.setCustomValidity(target.value !== '' && target.value.trim() === '' ? 'Write more than spaces.' : '');
}
