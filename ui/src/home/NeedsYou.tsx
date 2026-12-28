import { Fragment } from 'react';
import type { InboxEntry, TimelineEntry, WorkItem, WorkItemState } from '../api/client';
import { ExternalLink } from '../components/ExternalLink';
import { StateMark } from '../components/StateMark';
import { buttonVariants } from '../components/ui/button';
import { elapsed } from '../elapsed';
import { Words } from '../Markdown';
import type { Loaded } from '../useLoaded';
import type { Filters } from './filters';
import { box, Listed, PartHeading, Title, whyEmpty } from './Part';

type Props = {
  needs: Loaded<unknown>;
  entries: InboxEntry[];
  /** Those that the filters leave. */
  shown: InboxEntry[];
  /** Whether only what involves the person is here. */
  mine: boolean;
  change: (changed: Partial<Filters>) => void;
  now: number;
};

/** The Work Items that need a person, the one that waits longest first (RD-7). */
export function NeedsYou({ needs, entries, shown, mine, change, now }: Props) {
  const without = mine ? 'Nothing that involves you needs a person now.' : 'Nothing needs you now.';
  return (
    <section aria-labelledby="needs-you" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-x-4">
        <PartHeading id="needs-you" count={shown.length}>
          Needs you
        </PartHeading>
        <label className="flex min-h-11 cursor-pointer items-center gap-2 text-muted-foreground md:pointer-fine:min-h-9">
          <input
            type="checkbox"
            className="size-4 accent-primary"
            checked={mine}
            onChange={(event) => change({ mine: event.target.checked })}
          />
          Only involving me
        </label>
      </div>
      <Listed of={needs} what="What needs you" empty={whyEmpty(shown, entries.length, without)}>
        <ul className={box}>
          {shown.map((entry) => (
            <Waiting key={entry.work_item.reference} entry={entry} now={now} />
          ))}
        </ul>
      </Listed>
    </section>
  );
}

function Waiting({ entry: { work_item: item, needed }, now }: { entry: InboxEntry; now: number }) {
  // As the order of the inbox has it (`InboxItem.since`).
  const since = needed[0]?.at ?? item.started_at;
  const { page, button } = leadsTo(item, needed);
  const toMerge = item.state === 'completed' && !item.merged && item.change_proposal;
  return (
    <li className="flex flex-col gap-3 border-b border-border p-4 last:border-b-0 md:flex-row md:items-center md:gap-6 md:px-5">
      {/* On a wide screen the icon of the state stands beside the lines. */}
      <div className="flex min-w-0 grow flex-col gap-1 md:ps-7.5">
        <p className="flex flex-wrap gap-x-2 text-muted-foreground">
          <StateMark of={item} className="md:-ms-7.5 md:gap-3" /> <span>{item.reference}</span>{' '}
          {since && (
            <span className="max-md:ms-auto">
              <span className="max-md:sr-only">waits </span>
              <time dateTime={since} title={new Date(since).toLocaleString()}>
                {elapsed(Date.parse(since), now)}
              </time>
            </span>
          )}
        </p>
        <h3 className="text-base font-semibold">
          <Title of={item} page={page} />
        </h3>
        <p className="line-clamp-2 text-muted-foreground">
          <Asked of={item} needed={needed} />
        </p>
      </div>
      {toMerge ? (
        <ExternalLink href={toMerge.url} className={buttonVariants({})}>
          Open {toMerge.name}
        </ExternalLink>
      ) : (
        <a href={page} className={buttonVariants({})}>
          {button}
        </a>
      )}
    </li>
  );
}

/** The place on its page where a person does what the Work Item needs, and the button that leads there. */
function leadsTo({ reference, state, merged }: WorkItem, needed: TimelineEntry[]) {
  const page = `/work-items/${reference}`;
  // After the merge no agent goes on, so only closing is left.
  switch (merged ? undefined : state) {
    case 'waiting_for_input':
      return { page: `${page}#${needed[0]?.reference ?? 'actions'}`, button: 'Answer' };
    case 'idle':
      return { page: `${page}#actions`, button: 'Choose' };
    case 'human_handoff':
      return { page: `${page}#actions`, button: 'Resume' };
    default:
      return { page, button: 'Open' };
  }
}

/** What a person does about a Work Item of which no entry of the timeline tells more. */
const untold: Partial<Record<WorkItemState, string>> = {
  waiting_for_input: 'An agent asked a question. Answer it, so that the work goes on.',
  idle: 'Nothing runs now. Choose how the work goes on.',
  human_handoff: 'The work stopped. Look at the reason, and resume it.',
};

/** What a person has to do comes first, since only two lines are shown. */
function Asked({ of: item, needed }: { of: WorkItem; needed: TimelineEntry[] }) {
  if (item.merged) {
    return 'The Change Proposal was merged. When nothing is left to do, close this Work Item.';
  }
  return (
    <>
      {/* A completed one needs a person only while its Change Proposal is open. */}
      {item.state === 'completed' && `A person now merges ${item.change_proposal?.name ?? 'the Change Proposal'}. `}
      {needed.length === 0 && untold[item.state]}
      {needed.map(({ cause, text, questions = [] }, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: an entry has no ID, and none moves.
        <Fragment key={index}>
          {questions.map((question) => (
            <Fragment key={question.id}>
              <Words text={question.text} />{' '}
            </Fragment>
          ))}
          {cause} {text && <Words text={text} />}{' '}
        </Fragment>
      ))}
    </>
  );
}
