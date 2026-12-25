import { type ReactNode, useState } from 'react';
import { api, type TimelineEntry, type TimelineEntryKind } from '../api/client';
import { AnswerForm } from './AnswerForm';
import { ConversationEntry } from './ConversationEntry';
import { MessageForm } from './MessageForm';
import { StateChange } from './StateChange';

type Props = {
  entries: TimelineEntry[];
  /** The reference of the Work Item. */
  workItem: string;
  /** Called when Omnigrex has something that the person wrote. */
  onSent: () => void;
};

/**
 * What people and agents said, and how the state changed, the oldest first, and what a person can write to it. Only
 * one form for a text is there at a time, so that the page stays readable on a phone.
 */
export function Timeline({ entries, workItem, onSent }: Props) {
  const [amended, setAmended] = useState<string>();
  const [left, setLeft] = useState<string>();
  const rounds = new Map(
    entries.filter((entry) => entry.kind === 'question_round').map((entry) => [entry.reference, entry.questions]),
  );

  /** What a person can do with an entry: answer it, or amend it. */
  function writing({ kind, open = false, reference, questions }: TimelineEntry): ReactNode {
    if (reference === undefined) {
      return null;
    }
    if (questions) {
      return <AnswerForm workItem={workItem} round={reference} questions={questions} open={open} onSent={onSent} />;
    }
    if (!amendable.includes(kind)) {
      return null;
    }
    if (amended === undefined) {
      return (
        <button
          ref={left === reference ? focus : undefined}
          type="button"
          className="quiet"
          aria-label={`Amend ${reference}`}
          onClick={() => setAmended(reference)}
        >
          Amend
        </button>
      );
    }
    // Another amendment would take the place of the one that the person writes.
    if (amended !== reference) {
      return null;
    }
    const close = () => {
      setAmended(undefined);
      setLeft(reference);
    };
    return <AmendmentForm workItem={workItem} target={reference} onClose={close} onSent={onSent} />;
  }

  return (
    <>
      <section aria-labelledby="timeline" className="timeline">
        <h2 id="timeline">Timeline</h2>
        {entries.length === 0 && <p className="meaning">Nothing happened yet.</p>}
        {entries.map((entry, index) => {
          // What a person writes to an entry stays with it when the page reads its data again. Only an entry with a
          // reference takes something.
          const key = entry.reference ?? index;
          return entry.author ? (
            <ConversationEntry
              key={key}
              entry={entry}
              author={entry.author}
              asked={rounds.get(entry.target) ?? []}
              writing={writing(entry)}
            />
          ) : (
            <StateChange key={key} entry={entry} />
          );
        })}
      </section>
      {/* What the person began to write here is there again after an amendment. */}
      <section aria-labelledby="write" hidden={amended !== undefined}>
        <h2 id="write">Write</h2>
        <CommentForm workItem={workItem} onSent={onSent} />
      </section>
    </>
  );
}

/** What a person gave an agent, which they can correct. */
const amendable: TimelineEntryKind[] = ['answer', 'amendment', 'steering'];

/** Focuses the button that opened a form when it is there again. */
function focus(button: HTMLButtonElement | null) {
  button?.focus();
}

function CommentForm({ workItem, onSent }: { workItem: string; onSent: () => void }) {
  const params = (key: string) => ({ path: { reference: workItem }, header: { 'Idempotency-Key': key } });
  return (
    <MessageForm
      label="Comment or instruction"
      hint="An agent reads a comment when its next work starts. An instruction reaches the agent that works or waits now."
      sendings={[
        {
          name: 'comment',
          send: (text, key) =>
            api.POST('/api/work-items/{reference}/comments', { params: params(key), body: { text } }),
        },
        {
          name: 'instruction',
          send: (text, key) =>
            api.POST('/api/work-items/{reference}/steering', { params: params(key), body: { text } }),
        },
      ]}
      onSent={onSent}
    />
  );
}

function AmendmentForm(props: { workItem: string; target: string; onClose: () => void; onSent: () => void }) {
  const { workItem, target, onClose, onSent } = props;
  return (
    <MessageForm
      label={`Amendment of ${target}`}
      hint="It reaches the agent that works or waits now."
      sendings={[
        {
          name: 'amendment',
          send: (text, key) =>
            api.POST('/api/work-items/{reference}/amendments', {
              params: { path: { reference: workItem }, header: { 'Idempotency-Key': key } },
              body: { target, text },
            }),
        },
      ]}
      onSent={(finished) => {
        if (finished) {
          onClose();
        }
        onSent();
      }}
      asked
    >
      <button type="button" className="quiet" onClick={onClose}>
        Cancel
      </button>
    </MessageForm>
  );
}
