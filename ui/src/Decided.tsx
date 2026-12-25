import { type ReactNode, useEffect, useRef } from 'react';
import { Words } from './Markdown';
import type { Decision } from './writes';

/** Says what became of a write, on the screen and to a screen reader. */
export function Decided({ sending, decision }: { sending: boolean; decision?: Decision }) {
  const said = useRef<HTMLParagraphElement>(null);
  const done = decision?.status === 'accepted' || decision?.status === 'done_before';
  useEffect(() => {
    if (decision === undefined) {
      return;
    }
    // On a phone the page is longer than the screen.
    said.current?.scrollIntoView({ block: 'nearest' });
    // The button that was clicked may go now. Somebody who writes meanwhile goes on.
    if (done && !document.activeElement?.matches('input, textarea')) {
      said.current?.focus({ preventScroll: true });
    }
  }, [decision, done]);
  if (!sending && decision === undefined) {
    return null;
  }
  // A screen reader tells what changes in a status that is there already.
  const role = sending || done ? 'status' : 'alert';
  return (
    <p key={role} ref={said} role={role} tabIndex={-1} className={decision && `decision reason ${role}`}>
      {decision ? textOf(decision) : 'Sending…'}
    </p>
  );
}

function textOf(decision: Decision): ReactNode {
  switch (decision.status) {
    case 'accepted':
      return [
        decision.by ? `Done, by ${decision.by}.` : 'Done.',
        decision.later && 'The agent that this is for does not run now. It reads this when it next runs.',
        decision.waitsFor &&
          `The Stage ${decision.waitsFor} has not ended yet, so this starts after it, unless the work ends or stops first${
            decision.dropped ? ' or the Change Proposal has a new commit by then' : ''
          }. The timeline tells if it did not start, and then you can do it again or resume the work.`,
      ]
        .filter(Boolean)
        .join(' ');
    case 'done_before':
      return decision.you
        ? 'You did this before, and Omnigrex took what you sent then, so nothing changed now.'
        : `${decision.by} did this before you, so nothing changed now.`;
    default:
      return <Words text={decision.reason} />;
  }
}
