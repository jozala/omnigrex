import { type ReactNode, useId, useState } from 'react';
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
import type { Loaded } from '../useLoaded';
import { useWrites } from '../writes';

/** The states in which a Workflow Attempt is active, which closing ends. */
const active: WorkItemState[] = ['running', 'waiting_for_input', 'idle'];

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
  // What the person wrote for each action stays here when the action goes, such as after a refusal.
  const [texts, setTexts] = useState<Record<string, string>>({});
  if (actions.status === 'loading') {
    return null;
  }
  if (actions.status === 'failed') {
    return (
      <>
        <LoadingFailed title="What you can do now is not known" reason={actions.reason} again={readAgain} />
        <Decided sending={sending} decision={decision} />
      </>
    );
  }
  const handoff = workItem.state === 'human_handoff' && timeline.findLast(({ kind }) => kind === 'human_handoff');

  async function run(action: Action, id: string) {
    const decided = await write(action.key, (key) => send(workItem.reference, action, texts[id] ?? '', key));
    if (decided?.status === 'accepted') {
      setTexts((before) => ({ ...before, [id]: '' }));
    }
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }

  const shown = (action: Action) => {
    const id = `${action.kind} ${action.name ?? ''}`;
    return (
      <ActionForm
        key={id}
        action={action}
        text={texts[id] ?? ''}
        onText={(text) => setTexts((before) => ({ ...before, [id]: text }))}
        onRun={() => run(action, id)}
      >
        {action.kind === 'close' && active.includes(workItem.state) && (
          <p className="meaning">Closing cancels the active Attempt, and an agent that works on it stops.</p>
        )}
      </ActionForm>
    );
  };
  const ofKind = (...kinds: Action['kind'][]) => actions.data.actions.filter(({ kind }) => kinds.includes(kind));
  return (
    <section aria-labelledby="actions" className="actions">
      <h2 id="actions">What you can do</h2>
      <Decided sending={sending} decision={decision} />
      {handoff && (
        <div className="handoff">
          {handoff.cause && <p>{handoff.cause}</p>}
          {handoff.text && <Markdown text={handoff.text} />}
        </div>
      )}
      {ofKind('resume')
        .filter(({ admissible }) => admissible || handoff)
        .map(shown)}
      {ofKind('declared').map(shown)}
      {ofKind('close', 'reopen')
        .filter(({ admissible }) => admissible)
        .map(shown)}
    </section>
  );
}

const names: Record<Action['kind'], string> = { declared: '', resume: 'Resume', close: 'Close', reopen: 'Reopen' };

/** The button of an action, with what the action does, its text if it takes one, and why it is not possible now. */
function ActionForm(props: {
  action: Action;
  text: string;
  onText: (text: string) => void;
  onRun: () => void;
  children?: ReactNode;
}) {
  const { action, text, onText, onRun, children } = props;
  const id = useId();
  const name = action.name ?? names[action.kind];
  const takesText = action.kind === 'resume' || action.input === 'optional' || action.input === 'required';
  const required = action.input === 'required';
  return (
    <form
      className="action"
      onSubmit={(event) => {
        event.preventDefault();
        onRun();
      }}
    >
      <div id={id}>
        {action.description && <p>{action.description}</p>}
        {children}
        {action.reason && (
          <p className="meaning reason">
            <Words text={action.reason} />
          </p>
        )}
      </div>
      {/* A text that was refused stays, though the action may not be possible any more. */}
      {takesText && (action.admissible || text !== '') && (
        <label>
          {action.kind === 'resume' ? 'Note for the agent' : `Text for ${name}`}
          {!required && ' (optional)'}
          <textarea rows={3} required={required} value={text} onChange={(event) => onText(event.target.value)} />
        </label>
      )}
      <button type="submit" disabled={!action.admissible} aria-describedby={id}>
        {name}
      </button>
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
