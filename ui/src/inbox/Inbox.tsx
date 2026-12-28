import { useState } from 'react';
import { api, type InboxEntry, type TimelineEntry } from '../api/client';
import { ChangeProposal, needsNoAnswer, State } from '../facts';
import { useCurrent } from '../live/useCurrent';
import { Markdown } from '../Markdown';
import { LoadingFailed, Notice } from '../Notice';
import type { Loaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { At } from '../workItem/At';
import { onceMergedAdvice } from '../workItem/Facts';
import { Questions } from '../workItem/Questions';

type Props = {
  /** Every Work Item that waits, which the navigation counts on every page. */
  all: Loaded<{ entries: InboxEntry[] }>;
  /** Whether to show only what involves the person. */
  mine: boolean;
  setMine: (mine: boolean) => void;
};

/** The Work Items that wait for a person, the one that waits longest first (UI-Q22). */
export function Inbox({ all, mine, setMine }: Props) {
  useTitle('Inbox');
  const involving = useCurrent(
    mine ? 'mine' : 'none',
    mine ? (signal) => api.GET('/api/inbox', { params: { query: { involving_me: true } }, signal }) : undefined,
    { pause: 2000 },
  );
  const inbox = mine ? involving : all;
  const entries = inbox.status === 'loaded' ? inbox.data.entries : [];
  return (
    <>
      <h1>Inbox</h1>
      <label className="check">
        <input type="checkbox" checked={mine} onChange={(event) => setMine(event.target.checked)} />
        Only Work Items involving me
      </label>
      <p role="status">
        {inbox.status === 'loading' && 'Loading the inbox…'}
        {entries.length > 0 && (
          <strong>
            {entries.length} {entries.length === 1 ? 'Work Item waits' : 'Work Items wait'} for a person
          </strong>
        )}
      </p>
      {inbox.status === 'failed' && <LoadingFailed title="The inbox could not be loaded" reason={inbox.reason} />}
      {inbox.status === 'loaded' && entries.length === 0 && (
        <Notice
          title="Nothing waits for a person"
          text={mine ? 'No Work Item that involves you needs a person now.' : 'No Work Item needs a person now.'}
        />
      )}
      {entries.length > 0 && (
        <ul className="inbox">
          {entries.map((entry) => (
            <Waiting key={entry.work_item.reference} entry={entry} />
          ))}
        </ul>
      )}
    </>
  );
}

function Waiting({ entry: { work_item: item, needed } }: { entry: InboxEntry }) {
  const [first] = needed;
  // An entry of the timeline with a reference has an address, such as the round to answer.
  // After the merge a question has no form any more, and nobody has to answer it.
  const unasked = needsNoAnswer(item);
  const place = first?.reference && !unasked ? `#${first.reference}` : '';
  return (
    <li className="entry">
      <h2>
        <span className="reference">{item.reference}</span>{' '}
        <a href={`/work-items/${item.reference}${place}`}>{item.title}</a>
      </h2>
      <p className="origin">
        <State of={item} />
        <span>{item.repository}</span>
        {item.change_proposal && <ChangeProposal proposal={item.change_proposal} />}
        {first && (
          <span>
            since <At time={first.at} />
          </span>
        )}
      </p>
      {/* A completed one is here only while its Change Proposal is open. */}
      {item.state === 'completed' && (
        <p className="meaning">A person now merges the Change Proposal on the Code Host.</p>
      )}
      {item.merged && <p className="meaning">{onceMergedAdvice(item.state)}</p>}
      {(unasked ? [] : needed).map((entry, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: an entry has no ID, and none moves.
        <Needed key={index} entry={entry} />
      ))}
    </li>
  );
}

/** What the entry of the timeline asks of a person, or tells them. */
function Needed({ entry }: { entry: TimelineEntry }) {
  return (
    <>
      {entry.cause && <p>{entry.cause}</p>}
      {entry.text && <Markdown text={entry.text} />}
      {entry.questions && <Questions questions={entry.questions} />}
    </>
  );
}

const involvingMe = 'involving_me';

/** Whether to show only what involves the person. It is in the address, so the way back from a Work Item keeps it. */
export function useMine(): [boolean, (mine: boolean) => void] {
  const [mine, setMine] = useState(() => new URLSearchParams(window.location.search).get(involvingMe) === 'true');
  return [
    mine,
    (next) => {
      window.history.replaceState(null, '', next ? `?${involvingMe}=true` : window.location.pathname);
      setMine(next);
    },
  ];
}
