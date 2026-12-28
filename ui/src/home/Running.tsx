import { type ReactNode, useSyncExternalStore } from 'react';
import type { RunningTurn, WorkItem } from '../api/client';
import { ExternalLink } from '../components/ExternalLink';
import { StateIcon, stateName } from '../components/StateMark';
import { elapsed } from '../elapsed';
import { Started } from '../facts';
import { Activity } from '../live/Activity';
import { useRunningTurns } from '../live/useCurrent';
import type { Loaded } from '../useLoaded';
import { box, Listed, PartHeading, whyEmpty } from './Part';

type Props = {
  active: Loaded<unknown>;
  /** Whether Omnigrex told what needs a person. Otherwise the active Work Items that do are here, too. */
  inboxKnown: boolean;
  workItems: WorkItem[];
  /** Those that the filters leave. */
  shown: WorkItem[];
  now: number;
};

/** Where the navigation leaves enough room for the table. */
const roomy = matchMedia('(width >= 64rem)');

const useRoomy = () =>
  useSyncExternalStore(
    (changed) => {
      roomy.addEventListener('change', changed);
      return () => roomy.removeEventListener('change', changed);
    },
    () => roomy.matches,
  );

/** The active Work Items that need nobody now. */
export function Running({ active, inboxKnown, workItems, shown, now }: Props) {
  const turnsOf = useRunningTurns();
  const table = useRoomy();
  const doing = (item: WorkItem) => (
    <Doing item={item} turns={turnsOf(item.reference)} inboxKnown={inboxKnown} now={now} />
  );
  return (
    <section aria-labelledby="running" className="flex flex-col gap-3">
      <PartHeading id="running" count={active.status === 'loading' ? 0 : shown.length}>
        Running
      </PartHeading>
      <Listed
        of={active}
        what="The active Work Items"
        empty={whyEmpty(shown, workItems.length, 'No Work Item is running.')}
      >
        {table ? (
          <Table workItems={shown} doing={doing} now={now} />
        ) : (
          <List workItems={shown} doing={doing} now={now} />
        )}
      </Listed>
    </section>
  );
}

type DoingProps = { item: WorkItem; turns: RunningTurn[]; inboxKnown: boolean; now: number };

/** What the agent does, or else why none works (RD-12). */
function Doing({ item, turns, inboxKnown, now }: DoingProps) {
  if (turns.length > 0) {
    return <Activity turns={turns} stage={item.active_stage} />;
  }
  if (item.state !== 'running') {
    // One that still waits for an answer would be under "Needs you".
    return item.state === 'waiting_for_input' && !item.merged && inboxKnown ? 'Question answered' : stateName(item);
  }
  if (!item.stage_waits) {
    return null;
  }
  const { for: what, since } = item.stage_waits;
  return `Waiting for ${what === 'checks' ? 'CI' : 'a free agent'}${since ? `, ${elapsed(Date.parse(since), now)}` : ''}`;
}

type ShownProps = { workItems: WorkItem[]; doing: (item: WorkItem) => ReactNode; now: number };

function Table({ workItems, doing, now }: ShownProps) {
  const heading = 'px-5 py-2.5 font-medium text-muted-foreground';
  const cell = 'border-t border-border px-5 py-3.5 align-top font-normal';
  return (
    <div className={box}>
      <table className="w-full table-fixed">
        <thead>
          <tr>
            <th scope="col" className={`${heading} w-[40%] text-start`}>
              Work Item
            </th>
            <th scope="col" className={`${heading} w-[26%] text-start`}>
              Stage
            </th>
            <th scope="col" className={`${heading} w-[19%] text-start`}>
              Change Proposal
            </th>
            <th scope="col" className={`${heading} text-end`}>
              Started
            </th>
          </tr>
        </thead>
        <tbody>
          {workItems.map((item) => (
            <tr key={item.reference}>
              <th scope="row" className={`${cell} text-start`}>
                <div className="flex gap-3">
                  <StateIcon of={item} className="mt-0.5" />
                  <div className="min-w-0">
                    <Title of={item} />
                    <p className="text-muted-foreground">
                      {item.reference} in {item.repository}
                    </p>
                  </div>
                </div>
              </th>
              <td className={cell}>
                {item.active_stage} <div className="text-muted-foreground">{doing(item)}</div>
              </td>
              <td className={cell}>
                {item.change_proposal ? (
                  <ExternalLink href={item.change_proposal.url} className="text-primary hover:underline">
                    {item.change_proposal.name}
                  </ExternalLink>
                ) : (
                  <span className="text-muted-foreground">None yet</span>
                )}
              </td>
              <td className={`${cell} text-end tabular-nums [&_time]:whitespace-normal`}>
                {item.started_at && <Started at={item.started_at} now={now} />}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function List({ workItems, doing, now }: ShownProps) {
  return (
    <ul className={box}>
      {workItems.map((item) => (
        <li key={item.reference} className="flex gap-3 border-b border-border px-4 py-3.5 last:border-b-0">
          <StateIcon of={item} className="mt-0.5" />
          <div className="flex min-w-0 flex-col gap-1">
            <Title of={item} />
            <p className="text-muted-foreground">
              {item.reference}
              {item.started_at && (
                <>
                  , started <Started at={item.started_at} now={now} />
                </>
              )}
            </p>
            <div className="flex flex-wrap gap-x-2">
              <span className="font-semibold">{item.active_stage}</span>{' '}
              <div className="text-muted-foreground">{doing(item)}</div>
            </div>
            <p className="flex flex-wrap gap-x-3 text-muted-foreground">
              <span>{item.repository}</span>{' '}
              {item.change_proposal && (
                <ExternalLink href={item.change_proposal.url} className="-my-3 py-3 text-primary hover:underline">
                  {item.change_proposal.name}
                </ExternalLink>
              )}
            </p>
          </div>
        </li>
      ))}
    </ul>
  );
}

function Title({ of: { reference, title } }: { of: WorkItem }) {
  return (
    <a
      href={`/work-items/${reference}`}
      className="font-semibold text-foreground hover:underline max-lg:-my-3 max-lg:py-3"
    >
      {title}
    </a>
  );
}
