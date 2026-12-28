import { memo, type ReactNode, useId, useState } from 'react';
import { api, type TimelineEntry, type TimelineEntryKind, type WorkItem } from '../api/client';
import { aloneLink } from '../components/links';
import { Button } from '../components/ui/button';
import { Decided } from '../Decided';
import { HeadingsUnder, Words } from '../Markdown';
import type { Decision } from '../writes';
import { At } from './At';
import { ConversationEntry } from './ConversationEntry';
import { MessageForm, type Sending } from './MessageForm';
import { progressOf } from './progress';
import { RunEntry } from './RunEntry';
import { type AttemptItems, type Item, latestOf, runsOf } from './runs';
import { changes, StateChange } from './StateChange';

type Props = {
  entries: TimelineEntry[];
  /** The entries as they stand here. */
  attempts: AttemptItems[];
  workItem: WorkItem;
  /** Why no agent takes an instruction now. */
  steeringRefusal?: string;
  /** Called when Omnigrex decided about something that the person wrote, also to refuse it. */
  onSent: () => void;
};

/**
 * What people and agents said, each run of a Stage, and how the state changed, by Attempt and the oldest first (RD-5), and
 * what a person can write to it. Only one form for a text is there at a time, so that the page stays readable on a phone.
 * It can be long, and changes nothing while a person writes elsewhere on the page.
 */
export const Timeline = memo(function Timeline({ entries, attempts, workItem, steeringRefusal, onSent }: Props) {
  const { reference: name, merged = false } = workItem;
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
  const progress = progressOf(workItem, entries, runsOf(attempts));
  const latest = latestOf(entries, attempts);

  /** The amendment of an entry, if a person can write one. */
  function writing({ kind, reference, amendment_refusal }: TimelineEntry): ReactNode {
    if (reference === undefined || !amendable.includes(kind)) {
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
        workItem={name}
        target={reference}
        refusal={amendment_refusal}
        merged={merged}
        onClose={close}
        onSent={onSent}
      />
    );
  }

  function shown(item: Item): ReactNode {
    if ('run' in item) {
      return <RunEntry key={item.id} run={item.run} progress={progress(item.run)} />;
    }
    const { id, entry } = item;
    const change = changes[entry.kind];
    return change ? (
      <StateChange key={id} id={id} entry={entry} change={change} />
    ) : (
      <ConversationEntry
        key={id}
        id={id}
        entry={entry}
        asked={rounds.get(entry.target) ?? []}
        writing={writing(entry)}
      />
    );
  }

  return (
    <>
      <section aria-labelledby="timeline" className="grid min-w-0 gap-5">
        <div className="flex flex-wrap items-center justify-between gap-x-4">
          <h2 id="timeline" className="text-base font-semibold">
            Timeline
          </h2>
          {latest && (
            <a href={`#${latest}`} className={`${aloneLink} text-sm`}>
              Jump to latest
            </a>
          )}
        </div>
        {entries.length === 0 && <p className="text-muted-foreground">Nothing happened yet.</p>}
        {shared && amended === undefined && <NoAmendment id={sharedId} refusal={shared} />}
        <HeadingsUnder value={3}>
          {attempts.map(({ id, started, items }) => (
            <div key={id} className="grid min-w-0 gap-2.5">
              {started && (
                <h3 id={id} className="text-sm font-semibold text-muted-foreground">
                  Attempt {started.attempt}
                  <span className="font-normal">
                    , started <At time={started.at} />
                  </span>
                </h3>
              )}
              {items.length > 0 && (
                <div className="min-w-0 rounded-lg border border-border bg-card">{items.map(shown)}</div>
              )}
            </div>
          ))}
        </HeadingsUnder>
      </section>
      {/* What the person began to write here is there again after an amendment. */}
      <section aria-labelledby="write" className="grid min-w-0 gap-3" hidden={amended !== undefined}>
        <h2 id="write" className="text-base font-semibold">
          Write
        </h2>
        <CommentForm workItem={name} steeringRefusal={steeringRefusal} merged={merged} onSent={onSent} />
      </section>
    </>
  );
});

/** What a person gave an agent, which they can correct. */
const amendable: TimelineEntryKind[] = ['answer', 'amendment', 'steering'];

/** Focuses the button that opened a form when it is there again. */
function focus(button: HTMLElement | null) {
  button?.focus();
}

function NoAmendment({ id, refusal }: { id: string; refusal: string }) {
  return (
    <p id={id} className="text-sm text-muted-foreground wrap-anywhere">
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
    <div className="grid justify-items-start gap-1">
      <Button
        ref={focused ? focus : undefined}
        variant="ghost"
        className="-ms-3.5 text-primary"
        disabled={!!refusal}
        aria-label={`Amend ${target}`}
        aria-describedby={refusal && (told ?? id)}
        onClick={onClick}
      >
        Amend
      </Button>
      {refusal && !told && <NoAmendment id={id} refusal={refusal} />}
      <Decided sending={false} decision={decision} />
    </div>
  );
}

function CommentForm(props: { workItem: string; steeringRefusal?: string; merged: boolean; onSent: () => void }) {
  const { workItem, steeringRefusal, merged, onSent } = props;
  const params = (key: string) => ({ path: { reference: workItem }, header: { 'Idempotency-Key': key } });
  const comment: Sending = {
    name: 'comment',
    send: (text, key) => api.POST('/api/work-items/{reference}/comments', { params: params(key), body: { text } }),
  };
  const instruction: Sending = {
    name: 'instruction',
    send: (text, key) => api.POST('/api/work-items/{reference}/steering', { params: params(key), body: { text } }),
  };
  return (
    <MessageForm
      label="Comment or instruction"
      hint={
        <>
          {merged ? 'No agent reads a comment any more.' : 'An agent reads a comment when its next work starts.'}{' '}
          {steeringRefusal ? (
            <>
              No instruction now: <Words text={steeringRefusal} />
            </>
          ) : (
            !merged && 'An instruction reaches the agent that works or waits now.'
          )}
        </>
      }
      sendings={steeringRefusal ? [comment] : [comment, instruction]}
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
          ? 'The Change Proposal was merged, so no agent reads this any more.'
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
      <Button variant="ghost" onClick={() => onClose()}>
        Cancel
      </Button>
    </MessageForm>
  );
}
