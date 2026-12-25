import { type ReactNode, useId, useState } from 'react';
import { api, type TimelineEntry, type TimelineEntryKind } from '../api/client';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import type { Decision } from '../writes';
import { AnswerForm } from './AnswerForm';
import { ConversationEntry } from './ConversationEntry';
import { keysOf } from './keys';
import { MessageForm } from './MessageForm';
import { StateChange } from './StateChange';

type Props = {
  entries: TimelineEntry[];
  /** The reference of the Work Item. */
  workItem: string;
  /** Why no agent takes an instruction now. */
  steeringRefusal?: string;
  /** Whether the Change Proposal was merged, after which no agent starts work or goes on after a question (UI-Q55). */
  merged?: boolean;
  /** Called when Omnigrex decided about something that the person wrote, also to refuse it. */
  onSent: () => void;
};

/**
 * What people and agents said, and how the state changed, the oldest first, and what a person can write to it. Only
 * one form for a text is there at a time, so that the page stays readable on a phone.
 */
export function Timeline({ entries, workItem, steeringRefusal, merged = false, onSent }: Props) {
  const [amended, setAmended] = useState<string>();
  // The entry whose form went, and what became of the amendment, if one was sent.
  const [left, setLeft] = useState<{ reference: string; decision?: Decision }>();
  const rounds = new Map(
    entries.filter((entry) => entry.kind === 'question_round').map((entry) => [entry.reference, entry.questions]),
  );

  // A reason that all inputs share stands once, and their buttons refer to it.
  const inputs = entries.filter(({ kind, reference }) => amendable.includes(kind) && reference !== undefined);
  const refusal = inputs[0]?.amendment_refusal;
  const shared =
    inputs.length > 1 && inputs.every((entry) => entry.amendment_refusal === refusal) ? refusal : undefined;
  const sharedId = useId();
  const keys = keysOf(entries);

  /** What a person can do with an entry: answer it, or amend it. */
  function writing({ kind, open = false, reference, questions, amendment_refusal }: TimelineEntry): ReactNode {
    if (reference === undefined) {
      return null;
    }
    if (questions) {
      return (
        <AnswerForm
          workItem={workItem}
          round={reference}
          questions={questions}
          open={open && !merged}
          onSent={onSent}
        />
      );
    }
    if (!amendable.includes(kind)) {
      return null;
    }
    if (amended === undefined) {
      return (
        <AmendButton
          target={reference}
          refusal={amendment_refusal}
          told={shared ? sharedId : undefined}
          focused={left?.reference === reference}
          decision={left?.reference === reference ? left.decision : undefined}
          onClick={() => {
            setAmended(reference);
            setLeft(undefined);
          }}
        />
      );
    }
    // Another amendment would take the place of the one that the person writes.
    if (amended !== reference) {
      return null;
    }
    const close = (decision?: Decision) => {
      setAmended(undefined);
      setLeft({ reference, decision });
    };
    return (
      <AmendmentForm
        workItem={workItem}
        target={reference}
        refusal={amendment_refusal}
        merged={merged}
        onClose={close}
        onSent={onSent}
      />
    );
  }

  return (
    <>
      <section aria-labelledby="timeline" className="timeline">
        <h2 id="timeline">Timeline</h2>
        {entries.length === 0 && <p className="meaning">Nothing happened yet.</p>}
        {shared && amended === undefined && <NoAmendment id={sharedId} refusal={shared} />}
        {entries.map((entry, index) => {
          const key = keys[index];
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
        <CommentForm workItem={workItem} steeringRefusal={steeringRefusal} merged={merged} onSent={onSent} />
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

function NoAmendment({ id, refusal }: { id: string; refusal: string }) {
  return (
    <p id={id} className="meaning">
      No amendment now: <Words text={refusal} />
    </p>
  );
}

/** Opens the form for an amendment of target, unless Omnigrex refuses one now, and says why. */
function AmendButton(props: {
  target: string;
  refusal?: string;
  /** The ID of the element that tells the refusal already. */
  told?: string;
  focused: boolean;
  /** What became of the last amendment. */
  decision?: Decision;
  onClick: () => void;
}) {
  const { target, refusal, told, focused, decision, onClick } = props;
  const id = useId();
  return (
    <div className="amend">
      <button
        ref={focused ? focus : undefined}
        type="button"
        className="quiet"
        disabled={!!refusal}
        aria-label={`Amend ${target}`}
        aria-describedby={refusal && (told ?? id)}
        onClick={onClick}
      >
        Amend
      </button>
      {refusal && !told && <NoAmendment id={id} refusal={refusal} />}
      <Decided sending={false} decision={decision} />
    </div>
  );
}

function CommentForm(props: { workItem: string; steeringRefusal?: string; merged: boolean; onSent: () => void }) {
  const { workItem, steeringRefusal, merged, onSent } = props;
  const params = (key: string) => ({ path: { reference: workItem }, header: { 'Idempotency-Key': key } });
  return (
    <MessageForm
      label="Comment or instruction"
      hint={
        merged
          ? 'The Change Proposal was merged, so no agent reads a comment any more. An instruction only reaches an agent that works now.'
          : 'An agent reads a comment when its next work starts. An instruction reaches the agent that works or waits now.'
      }
      sendings={[
        {
          name: 'comment',
          send: (text, key) =>
            api.POST('/api/work-items/{reference}/comments', { params: params(key), body: { text } }),
        },
        {
          name: 'instruction',
          refusal: steeringRefusal,
          send: (text, key) =>
            api.POST('/api/work-items/{reference}/steering', { params: params(key), body: { text } }),
        },
      ]}
      onSent={onSent}
    />
  );
}

function AmendmentForm(props: {
  workItem: string;
  target: string;
  refusal?: string;
  merged: boolean;
  onClose: (decision?: Decision) => void;
  onSent: () => void;
}) {
  const { workItem, target, refusal, merged, onClose, onSent } = props;
  return (
    <MessageForm
      label={`Amendment of ${target}`}
      hint={
        merged
          ? `The Change Proposal was merged, so only an agent that works now reads this, if ${target} was for it.`
          : `It goes to the agent that ${target} was for. When that agent does not run now, it reads it when it next runs.`
      }
      sendings={[
        {
          name: 'amendment',
          refusal,
          send: (text, key) =>
            api.POST('/api/work-items/{reference}/amendments', {
              params: { path: { reference: workItem }, header: { 'Idempotency-Key': key } },
              body: { target, text },
            }),
        },
      ]}
      onSent={(finished, decision) => {
        if (finished) {
          onClose(decision);
        }
        onSent();
      }}
      asked
    >
      <button type="button" className="quiet" onClick={() => onClose()}>
        Cancel
      </button>
    </MessageForm>
  );
}
