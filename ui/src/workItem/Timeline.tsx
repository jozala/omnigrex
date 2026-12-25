import type { TimelineEntry } from '../api/client';
import { ConversationEntry } from './ConversationEntry';
import { StateChange } from './StateChange';

/** What people and agents said, and how the state changed, the oldest first. */
export function Timeline({ entries }: { entries: TimelineEntry[] }) {
  const rounds = new Map(
    entries.filter((entry) => entry.kind === 'question_round').map((entry) => [entry.reference, entry.questions]),
  );
  return (
    <section aria-labelledby="timeline" className="timeline">
      <h2 id="timeline">Timeline</h2>
      {entries.length === 0 && <p className="meaning">Nothing happened yet.</p>}
      {entries.map((entry, index) =>
        entry.author ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: an entry has no ID, and none moves.
          <ConversationEntry key={index} entry={entry} author={entry.author} asked={rounds.get(entry.target) ?? []} />
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: an entry has no ID, and none moves.
          <StateChange key={index} entry={entry} />
        ),
      )}
    </section>
  );
}
