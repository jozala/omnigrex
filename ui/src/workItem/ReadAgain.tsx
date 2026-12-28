import type { ReactNode } from 'react';
import type { ActionList } from '../api/client';
import { LoadingFailed } from '../Notice';
import type { Loaded } from '../useLoaded';

type ReadProps = {
  actions: Loaded<ActionList>;
  /** Reads the page again. */
  readAgain: () => void;
};

/** That the actions are not there yet, or why they could not be read. */
export function ActionsRead({ actions, readAgain }: ReadProps) {
  switch (actions.status) {
    case 'loading':
      return <p role="status">Loading what you can do…</p>;
    case 'failed':
      return <LoadingFailed title="What you can do now is not known" reason={actions.reason} again={readAgain} />;
    default:
      return null;
  }
}

type Props = {
  /** Whether what stands below is from before the Work Item changed, and is being read again. */
  reading: boolean;
  /** What says that. It is no news, so no screen reader is told. */
  text?: string;
  children: ReactNode;
};

/**
 * A heading, with a word beside it while what stands below is read again. The word has only the rest of the line, whose
 * gap is always there, so nothing moves.
 */
export function ReadAgain({ reading, text = 'Loading…', children }: Props) {
  return (
    <div className="flex min-w-0 items-baseline gap-3">
      {children}
      <span className="min-w-0 flex-1 truncate text-end text-sm font-normal text-muted-foreground">
        {reading && text}
      </span>
    </div>
  );
}
