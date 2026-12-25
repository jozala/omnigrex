import { type ReactNode, useEffect, useRef } from 'react';
import { Words } from './Markdown';
import type { Decision } from './writes';

/** Says what became of a write. One that was accepted says nothing, since the page then shows what it did. */
export function Decided({ sending, decision }: { sending: boolean; decision?: Decision }) {
  if (sending) {
    return <p role="status">Sending…</p>;
  }
  switch (decision?.status) {
    case 'done_before':
      return <Outcome role="status">{decision.by} did this before you, so nothing changed now.</Outcome>;
    case 'refused':
    case 'failed':
      return (
        <Outcome role="alert">
          <Words text={decision.reason} />
        </Outcome>
      );
    default:
      return null;
  }
}

function Outcome({ role, children }: { role: 'alert' | 'status'; children: ReactNode }) {
  const shown = useRef<HTMLParagraphElement>(null);
  // On a phone the page is longer than the screen.
  useEffect(() => {
    // Chromium returns a promise, which is no function that cleans up.
    shown.current?.scrollIntoView({ block: 'nearest' });
  }, []);
  return (
    <p ref={shown} role={role} className={`outcome reason ${role}`}>
      {children}
    </p>
  );
}
