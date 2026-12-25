import { useEffect, useState } from 'react';
import type { CIOutcome, WorkItem } from '../api/client';
import { elapsed } from './elapsed';
import { states } from './filters';

const outcomes: Record<CIOutcome, string> = { passed: 'Passed', failed: 'Failed', timed_out: 'Timed out' };

/** The rows of the overview. On a phone each row is a card, whose cells name their column (data-label). */
export function WorkItemTable({ workItems }: { workItems: WorkItem[] }) {
  const now = useNow();
  return (
    <table className="work-items">
      <thead>
        <tr>
          <th scope="col">Work Item</th>
          <th scope="col">Repository</th>
          <th scope="col">Workflow</th>
          <th scope="col">State</th>
          <th scope="col">Stage</th>
          <th scope="col">Change Proposal</th>
          <th scope="col">Last CI</th>
          <th scope="col">Started</th>
        </tr>
      </thead>
      <tbody>
        {workItems.map((item) => (
          <tr key={item.reference}>
            <th scope="row">
              <span className="reference">{item.reference}</span> {item.title}
            </th>
            <td data-label="Repository">{item.repository}</td>
            <td data-label="Workflow">{item.workflow}</td>
            <td data-label="State">
              <span className={`state ${item.state}`}>{states[item.state].label}</span>
            </td>
            <td data-label="Stage">{item.active_stage}</td>
            <td data-label="Change Proposal">
              {item.change_proposal && (
                <a href={item.change_proposal.url} target="_blank" rel="noopener noreferrer">
                  {item.change_proposal.name}
                </a>
              )}
            </td>
            <td data-label="Last CI">
              {item.ci_outcome && <span className={`ci ${item.ci_outcome}`}>{outcomes[item.ci_outcome]}</span>}
            </td>
            <td data-label="Started">{item.started_at && <Started at={item.started_at} now={now} />}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Started({ at, now }: { at: string; now: number }) {
  return (
    <time dateTime={at} title={new Date(at).toLocaleString()}>
      {elapsed(Date.parse(at), now)} ago
    </time>
  );
}

/** The current time, which goes on while the page is open. */
function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 15_000);
    return () => clearInterval(timer);
  }, []);
  return now;
}
