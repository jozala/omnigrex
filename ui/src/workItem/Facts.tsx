import type { ReactNode } from 'react';
import type { TimelineEntry, WorkItem, WorkItemPage } from '../api/client';
import { ChangeProposal, LastCI, Started, State, useNow } from '../facts';
import { Activity } from '../live/Activity';
import { useRunningTurns } from '../live/useCurrent';
import { states } from '../overview/filters';

type Props = {
  workItem: WorkItem;
  timeline: TimelineEntry[];
  afterMerge?: WorkItemPage['after_merge'];
};

/** What the states that promise more work mean after the merge. */
const onceMerged: Partial<Record<WorkItem['state'], string>> = {
  waiting_for_input: 'An agent asked a question, but an answer does not continue its work any more.',
  idle: 'Nothing runs or is queued.',
};

/** What the merge means for the work, and what a person does with what remains. */
export function onceMergedAdvice(state: WorkItem['state']): string {
  const over =
    'The Change Proposal was merged, so no agent starts work on it again. Further work needs a new Work Item.';
  return state === 'closed' ? over : `${over} When nothing is left to do, close this Work Item.`;
}

/** Where the Work Item stands. A fact that it does not have is left out. */
export function Facts({ workItem, timeline, afterMerge }: Props) {
  const now = useNow();
  const turns = useRunningTurns()(workItem.reference);
  const round = workItem.state === 'waiting_for_input' && timeline.find(({ open }) => open)?.reference;
  return (
    <>
      <dl className="facts">
        <Fact name="State">
          <State of={workItem} />
        </Fact>
        <Fact name="Stage">
          {(workItem.active_stage || turns.length > 0) && (
            <>
              {workItem.active_stage}
              <Activity turns={turns} stage={workItem.active_stage} />
            </>
          )}
        </Fact>
        <Fact name="Workflow">{workItem.workflow}</Fact>
        <Fact name="Repository">{workItem.repository}</Fact>
        <Fact name="Change Proposal">
          {workItem.change_proposal && <ChangeProposal proposal={workItem.change_proposal} />}
        </Fact>
        <Fact name="Last CI">{workItem.ci_outcome && <LastCI outcome={workItem.ci_outcome} />}</Fact>
        <Fact name="Started">{workItem.started_at && <Started at={workItem.started_at} now={now} />}</Fact>
      </dl>
      <p className="meaning">
        {(workItem.merged && onceMerged[workItem.state]) || states[workItem.state].meaning}
        {workItem.merged && ` ${onceMergedAdvice(workItem.state)}`}
        {round && (
          <>
            {' '}
            <a href={`#${round}`}>Answer {round}</a>
          </>
        )}
        {afterMerge && workItem.change_proposal && (
          <>
            {' '}
            A person now merges <ChangeProposal proposal={workItem.change_proposal} /> on the Code Host.{' '}
            {afterMerge === 'closes' ? 'Omnigrex then closes the Work Item.' : 'The Work Item then stays open.'}
          </>
        )}
      </p>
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
