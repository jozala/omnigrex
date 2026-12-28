import { useEffect, useState } from 'react';
import type { CIOutcome, WorkItem } from './api/client';
import { elapsed } from './elapsed';

// The facts of a Work Item, as its own page and Home show them.

/** The words tell the outcome. The colour only helps to find what needs a person. */
const outcomes: Record<CIOutcome, { name: string; colour: string }> = {
  passed: { name: 'Passed', colour: 'text-success' },
  failed: { name: 'Failed', colour: 'text-destructive' },
  timed_out: { name: 'Timed out', colour: 'text-attention' },
};

/** Whether an agent waits for an answer that does not continue it, since the Change Proposal was merged (UI-Q55). */
export const needsNoAnswer = ({ state, merged }: Pick<WorkItem, 'state' | 'merged'>) =>
  merged === true && state === 'waiting_for_input';

export function LastCI({ outcome }: { outcome: CIOutcome }) {
  const { name, colour } = outcomes[outcome];
  return <span className={colour}>{name}</span>;
}

export function Started({ at, now }: { at: string; now: number }) {
  return (
    <time dateTime={at} className="whitespace-nowrap" title={new Date(at).toLocaleString()}>
      {elapsed(Date.parse(at), now)} ago
    </time>
  );
}

/** The current time, which goes on while the page is open. */
export function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 15_000);
    return () => clearInterval(timer);
  }, []);
  return now;
}
