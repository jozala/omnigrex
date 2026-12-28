import type { ReactNode } from 'react';
import type { WorkItem } from '../api/client';
import { ExternalLink } from '../components/ExternalLink';
import { aloneLink } from '../components/links';
import { LastCI, Started, useNow } from '../facts';

/** What the merge means for the work, and what a person does with what remains. */
export function onceMergedAdvice(state: WorkItem['state']): string {
  const over =
    'The Change Proposal was merged, so no agent starts work on it again. Further work needs a new Work Item.';
  return state === 'closed' ? over : `${over} When nothing is left to do, close this Work Item.`;
}

/** How the name of a fact looks, also of one that has a heading, because it holds more than a value. */
export const factName = 'text-sm font-normal text-muted-foreground';

/** The facts of a Work Item that have a value each. One that it does not have is left out. */
export function Facts({ workItem }: { workItem: WorkItem }) {
  const now = useNow();
  return (
    <dl className="grid gap-x-4 gap-y-3.5 @xs:grid-cols-2">
      <Fact name="Repository">{workItem.repository}</Fact>
      <Fact name="Workflow">{workItem.workflow}</Fact>
      <Fact name="Change Proposal">
        {workItem.change_proposal && (
          <ExternalLink href={workItem.change_proposal.url} className={aloneLink}>
            {workItem.change_proposal.name}
          </ExternalLink>
        )}
      </Fact>
      <Fact name="Last CI">{workItem.ci_outcome && <LastCI outcome={workItem.ci_outcome} />}</Fact>
      <Fact name="Started">{workItem.started_at && <Started at={workItem.started_at} now={now} />}</Fact>
    </dl>
  );
}

function Fact({ name, children }: { name: string; children: ReactNode }) {
  return children ? (
    <div className="min-w-0">
      <dt className={factName}>{name}</dt>
      <dd className="font-medium wrap-anywhere">{children}</dd>
    </div>
  ) : null;
}
