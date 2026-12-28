import { type ReactNode, useEffect, useRef } from 'react';
import { doAgain } from './again';
import type { WorkItem } from './api/client';
import { cn } from './components/cn';
import { needsNoAnswer } from './facts';
import { Words } from './Markdown';
import type { Decision } from './writes';

type Props = {
  sending: boolean;
  decision?: Decision;
  /** The Work Item as it is now, for a write that may start a Stage. */
  workItem?: WorkItem;
};

/** Says what became of a write, on the screen and to a screen reader. */
export function Decided({ sending, decision, workItem }: Props) {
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
    <p
      key={role}
      ref={said}
      role={role}
      tabIndex={-1}
      className={cn(
        // Omnigrex gives its reasons as the end of a sentence.
        'min-w-0 border-l-3 py-1 pl-3 first-letter:uppercase',
        sending ? 'border-border text-muted-foreground' : done ? 'border-success' : 'border-destructive',
      )}
    >
      {decision ? textOf(decision, workItem) : 'Sending…'}
    </p>
  );
}

function textOf(decision: Decision, workItem?: WorkItem): ReactNode {
  switch (decision.status) {
    case 'accepted':
      return [
        decision.by ? `Done, by ${decision.by}.` : 'Done.',
        decision.later && 'The agent that this is for does not run now. It reads this when it next runs.',
        decision.waitsFor &&
          (workItem && needsNoAnswer(workItem)
            ? `This waits for the Stage ${decision.waitsFor}, which waits for an answer, and after the merge no answer continues it.`
            : `The Stage ${decision.waitsFor} has not ended yet, so this starts after it, unless the work ends or stops first${
                decision.dropped ? ' or the Change Proposal has a new commit by then' : ''
              }. ${doAgain(workItem?.merged)}`),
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
