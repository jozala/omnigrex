import type { WorkItem } from '../api/client';
import { ChangeProposal, LastCI, Started, State, useNow } from '../facts';
import { Activity } from '../live/Activity';
import { useRunningTurns } from '../live/useCurrent';
import { Cost } from '../usage/figures';

/** The rows of the overview. On a phone each row is a card, whose cells name their column (data-label). */
export function WorkItemTable({ workItems }: { workItems: WorkItem[] }) {
  const now = useNow();
  const turnsOf = useRunningTurns();
  return (
    <div className="table">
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
            <th scope="col">Estimated cost</th>
          </tr>
        </thead>
        <tbody>
          {workItems.map((item) => (
            <tr key={item.reference}>
              <th scope="row">
                <span className="reference">{item.reference}</span>{' '}
                <a href={`/work-items/${item.reference}`}>{item.title}</a>
              </th>
              <td data-label="Repository">{item.repository}</td>
              <td data-label="Workflow">{item.workflow}</td>
              <td data-label="State">
                <State state={item.state} />
              </td>
              <td data-label="Stage">
                {item.active_stage}
                <Activity turns={turnsOf(item.reference)} stage={item.active_stage} />
              </td>
              <td data-label="Change Proposal">
                {item.change_proposal && <ChangeProposal proposal={item.change_proposal} />}
              </td>
              <td data-label="Last CI">{item.ci_outcome && <LastCI outcome={item.ci_outcome} />}</td>
              <td data-label="Started">{item.started_at && <Started at={item.started_at} now={now} />}</td>
              <td data-label="Estimated cost">
                {item.usage && (
                  <span>
                    <Cost usage={item.usage} />
                  </span>
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
