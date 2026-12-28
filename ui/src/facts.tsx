import { useEffect, useState } from 'react';
import type { CIOutcome, WorkItem } from './api/client';
import { ExternalLink } from './components/ExternalLink';
import { elapsed } from './overview/elapsed';
import { states } from './overview/filters';

// The facts of a Work Item, as the overview and its own page show them.

const outcomes: Record<CIOutcome, string> = { passed: 'Passed', failed: 'Failed', timed_out: 'Timed out' };

/** Whether an agent waits for an answer that does not continue it, since the Change Proposal was merged (UI-Q55). */
export const needsNoAnswer = ({ state, merged }: Pick<WorkItem, 'state' | 'merged'>) =>
  merged === true && state === 'waiting_for_input';

export function State({ of }: { of: Pick<WorkItem, 'state' | 'merged'> }) {
  if (needsNoAnswer(of)) {
    return <span className="state">No answer needed</span>;
  }
  return <span className={`state ${of.state}`}>{states[of.state].label}</span>;
}

export function LastCI({ outcome }: { outcome: CIOutcome }) {
  return <span className={`ci ${outcome}`}>{outcomes[outcome]}</span>;
}

export function ChangeProposal({ proposal }: { proposal: NonNullable<WorkItem['change_proposal']> }) {
  return <ExternalLink href={proposal.url}>{proposal.name}</ExternalLink>;
}

export function Started({ at, now }: { at: string; now: number }) {
  return (
    <time dateTime={at} title={new Date(at).toLocaleString()}>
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
