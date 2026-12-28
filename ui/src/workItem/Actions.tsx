import { type ReactNode, useId, useRef, useState } from 'react';
import { doAgain } from '../again';
import {
  type Action,
  type ActionList,
  api,
  type TimelineEntry,
  type WorkItem,
  type WorkItemState,
} from '../api/client';
import { Decided } from '../Decided';
import { Markdown, Words } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { notBlank } from '../notBlank';
import { type Loaded, latest } from '../useLoaded';
import { useWrites } from '../writes';
import { Before } from './Before';

/** The states in which a Workflow Attempt is active, which closing ends. */
const active: WorkItemState[] = ['running', 'waiting_for_input', 'idle'];

/** What a person wrote for an action, which stays until it was sent or they clear it, also when the action goes. */
type Draft = { action: Action; text: string };

type Props = {
  workItem: WorkItem;
  timeline: TimelineEntry[];
  actions: Loaded<ActionList>;
  /** Reads the page again. */
  readAgain: () => void;
};

/**
 * What moves the Work Item forward: the actions that its Workflow declares, with why one is not possible now (UI-Q12),
 * a resume, beside why the work stopped (UI-Q40), and closing or reopening, whichever its state leaves.
 */
export function Actions({ workItem, timeline, actions, readAgain }: Props) {
  const { sending, decision, write } = useWrites();
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const mergedId = useId();
  if (actions.status === 'loading') {
    return (
      <section aria-labelledby="actions" className="grid min-w-0 gap-3">
        <h2 id="actions" className="text-base font-semibold">
          What you can do
        </h2>
        <p role="status">Loading what you can do…</p>
      </section>
    );
  }
  const list = latest(actions);
  const offered = list?.actions ?? [];
  const handoff = workItem.state === 'human_handoff' && timeline.findLast(({ kind }) => kind === 'human_handoff');
  // Only after a Human Handoff does the next Turn get the note of a resume, whatever its Stage reads.
  const takesText = ({ kind, input }: Action) =>
    kind === 'resume' ? !!handoff : input === 'optional' || input === 'required';
  const textFor = (action: Action) => drafts[idOf(action)]?.text ?? '';
  const change = (action: Action, text: string) =>
    setDrafts((before) => ({ ...before, [idOf(action)]: { action, text } }));

  async function run(action: Action) {
    const text = takesText(action) ? textFor(action) : '';
    const decided = await write(idOf(action), action.key, (key) => send(workItem.reference, action, text, key), text);
    if (decided?.status === 'accepted') {
      // What was written since the click was not sent.
      setDrafts((before) =>
        before[idOf(action)]?.text === text ? { ...before, [idOf(action)]: { action, text: '' } } : before,
      );
    }
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }

  const shown = (action: Action) => (
    <ActionForm
      key={idOf(action)}
      action={action}
      takesText={takesText(action)}
      text={textFor(action)}
      onText={(text) => change(action, text)}
      onRun={() => run(action)}
      confirmClose={action.kind === 'close' && active.includes(workItem.state) ? workItem.reference : undefined}
      told={action.merged ? mergedId : undefined}
    >
      {action.stage && <p className="meaning">Starts a new Attempt at the Stage {action.stage}.</p>}
      {action.kind === 'close' && active.includes(workItem.state) && (
        <p className="meaning">Closing cancels the active Attempt, and an agent that works on it stops.</p>
      )}
    </ActionForm>
  );
  const ofKind = (...kinds: Action['kind'][]) => offered.filter(({ kind }) => kinds.includes(kind));
  const moves = [
    ...ofKind('resume').filter((action) => action.admissible || handoff || textFor(action) !== ''),
    ...ofKind('declared'),
  ];
  const gone = Object.values(drafts)
    .filter(({ action, text }) => text !== '' && !offered.some((other) => idOf(other) === idOf(action)))
    .map(({ action }) => ({ ...action, admissible: false, merged: false, reason: 'this action is not offered now.' }));
  return (
    <section aria-labelledby="actions" className="grid min-w-0 gap-3">
      <h2 id="actions" className="text-base font-semibold">
        What you can do
      </h2>
      {actions.status === 'failed' && (
        <LoadingFailed title="What you can do now is not known" reason={actions.reason} again={readAgain} />
      )}
      <Decided sending={sending} decision={decision} workItem={workItem} />
      {handoff && (
        <div className="handoff">
          {handoff.cause && <p>{handoff.cause}</p>}
          {handoff.text && <Markdown text={handoff.text} />}
        </div>
      )}
      {/* What several actions share stands once. */}
      {moves.some(({ merged }) => merged) && (
        <p id={mergedId} className="meaning">
          The Change Proposal was merged, so the disabled actions that give no other reason do not start any more.
        </p>
      )}
      {moves.some(({ note }) => note) && <p className="meaning">{doAgain(workItem.merged)}</p>}
      {/* One list, so that a form in which somebody writes stays the same one when its action goes. */}
      {[
        ...moves.map(shown),
        list?.unavailable && (
          <p key="unavailable" className="meaning reason">
            <Words text={list.unavailable} />
          </p>
        ),
        ...gone.map(shown),
        ...ofKind('close', 'reopen')
          .filter(({ admissible }) => admissible)
          .map(shown),
      ]}
    </section>
  );
}

const idOf = ({ kind, name }: Action) => `${kind} ${name ?? ''}`;

const names: Record<Action['kind'], string> = { declared: '', resume: 'Resume', close: 'Close', reopen: 'Reopen' };

/** The button of an action, with what the action does, its text if it takes one, and why it is not possible now. */
function ActionForm(props: {
  action: Action;
  takesText: boolean;
  text: string;
  onText: (text: string) => void;
  onRun: () => void;
  /** Closing an active Attempt needs confirmation; other actions stay one click. */
  confirmClose?: string;
  /** The ID of the element that tells already why the action is not possible now. */
  told?: string;
  children?: ReactNode;
}) {
  const { action, takesText, text, onText, onRun, told, children, confirmClose } = props;
  const id = useId();
  const confirmation = useRef<HTMLDialogElement>(null);
  const confirmed = useId();
  const meaning = useId();
  const name = action.name ?? names[action.kind];
  const required = action.input === 'required';
  return (
    <form
      className="action"
      onSubmit={(event) => {
        event.preventDefault();
        if (confirmClose) {
          confirmation.current?.showModal();
        } else {
          onRun();
        }
      }}
    >
      <div id={id}>
        {action.description && <p>{action.description}</p>}
        {children}
        {(action.warning || action.note) && (
          <p className="before">
            <Before {...action} />
          </p>
        )}
        {action.reason && !told && (
          <p className="meaning reason">
            <Words text={action.reason} />
          </p>
        )}
      </div>
      {/* What somebody wrote stays, though the action may not be possible or take a text any more. */}
      {((takesText && action.admissible) || text !== '') && (
        <label>
          {action.kind === 'resume' ? 'Note for the agent' : `Text for ${name}`}
          {!required && ' (optional)'}
          <textarea
            rows={3}
            required={required}
            value={text}
            onChange={(event) => {
              if (required) {
                notBlank(event);
              }
              onText(event.target.value);
            }}
          />
        </label>
      )}
      {!takesText && action.admissible && text !== '' && (
        <p className="meaning reason">{name} takes no text now, so this one is not sent.</p>
      )}
      <button type="submit" disabled={!action.admissible} aria-describedby={told ? `${id} ${told}` : id}>
        {name}
      </button>
      {confirmClose && (
        <dialog ref={confirmation} aria-labelledby={confirmed} aria-describedby={meaning}>
          <h2 id={confirmed}>Close {confirmClose}?</h2>
          <p id={meaning}>
            Closing cancels the active Attempt and stops any agent working on it. Reopening starts nothing; resuming
            begins a new Attempt.
          </p>
          <div className="buttons">
            <button type="button" onClick={() => confirmation.current?.close()}>
              Keep open
            </button>
            <button
              type="button"
              onClick={() => {
                confirmation.current?.close();
                onRun();
              }}
            >
              Close Work Item
            </button>
          </div>
        </dialog>
      )}
    </form>
  );
}

function send(reference: string, action: Action, text: string, key: string) {
  const path = { reference };
  const header = { 'Idempotency-Key': key };
  switch (action.kind) {
    case 'declared':
      return api.POST('/api/work-items/{reference}/actions/{action}', {
        params: { path: { ...path, action: action.name ?? '' }, header },
        body: text ? { text } : {},
      });
    case 'resume':
      return api.POST('/api/work-items/{reference}/resume', {
        params: { path, header },
        body: text ? { note: text } : {},
      });
    case 'close':
      return api.POST('/api/work-items/{reference}/close', { params: { path, header } });
    case 'reopen':
      return api.POST('/api/work-items/{reference}/reopen', { params: { path, header } });
  }
}
