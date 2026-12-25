import type { ReactNode } from 'react';
import type { WorkItem } from '../api/client';
import { ChangeProposal, LastCI, Started, State, useNow } from '../facts';
import { states } from '../overview/filters';

/** Where the Work Item stands. A fact that it does not have is left out. */
export function Facts({ workItem }: { workItem: WorkItem }) {
  const now = useNow();
  return (
    <>
      <dl className="facts">
        <Fact name="State">
          <State state={workItem.state} />
        </Fact>
        <Fact name="Stage">{workItem.active_stage}</Fact>
        <Fact name="Workflow">{workItem.workflow}</Fact>
        <Fact name="Repository">{workItem.repository}</Fact>
        <Fact name="Change Proposal">
          {workItem.change_proposal && <ChangeProposal proposal={workItem.change_proposal} />}
        </Fact>
        <Fact name="Last CI">{workItem.ci_outcome && <LastCI outcome={workItem.ci_outcome} />}</Fact>
        <Fact name="Started">{workItem.started_at && <Started at={workItem.started_at} now={now} />}</Fact>
      </dl>
      <p className="meaning">{states[workItem.state].meaning}</p>
    </>
  );
}

function Fact({ name, children }: { name: string; children: ReactNode }) {
  return children ? (
    <div>
      <dt>{name}</dt>
      <dd>{children}</dd>
    </div>
  ) : null;
}
