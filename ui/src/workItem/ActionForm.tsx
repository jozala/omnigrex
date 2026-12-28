import { useId, useState } from 'react';
import type { Action, WorkItem, WorkItemState } from '../api/client';
import { cn } from '../components/cn';
import { Dialog } from '../components/Dialog';
import { expectField, TextField } from '../components/TextField';
import { Button } from '../components/ui/button';
import { Before, Reason } from './Reason';
import { type Acting, idOf, type Place } from './useActing';

/** The states in which a Workflow Attempt is active, which closing ends. */
const active: WorkItemState[] = ['running', 'waiting_for_input', 'idle'];

const names: Record<Action['kind'], string> = { declared: '', resume: 'Resume', close: 'Close', reopen: 'Reopen' };

type Props = {
  action: Action;
  acting: Acting;
  workItem: WorkItem;
  place: Place;
  /** The ID of the element that tells already why the action is not possible now. */
  told?: string;
};

/**
 * The button of an action, with what the action does, its text if it takes one, and why it is not possible now. In the
 * side column the button opens the field first (RD-14). In the panel a note is optional beside it (RD-15).
 */
export function ActionForm({ action, acting, workItem, place, told }: Props) {
  const { kind, admissible, stage, description, reason } = action;
  const id = useId();
  const meaning = useId();
  const [asking, setAsking] = useState(false);
  const { text, open } = acting.draftOf(action);
  const name = action.name ?? names[kind];
  const inPanel = place === 'main';
  const required = action.input === 'required';
  const takesText = acting.takesText(action) && admissible;
  // What somebody wrote stays, though the action may not be possible or take a text any more.
  const written = text !== '';
  const hasField = written || (takesText && (open || (inPanel && (required || kind === 'resume'))));
  const cancels = kind === 'close' && active.includes(workItem.state);
  if (asking && !(cancels && admissible)) {
    // The work ended meanwhile, so nothing is left to ask.
    setAsking(false);
  }
  // A choice tells first what it does. The others are known.
  const toldFirst = inPanel && kind === 'declared';

  function openField() {
    expectField(idOf(action));
    acting.open(action);
  }

  const texts = (
    <div
      id={id}
      className={cn('grid min-w-0 gap-1 wrap-anywhere empty:hidden', !toldFirst && 'text-sm text-muted-foreground')}
    >
      {description && <p>{description}</p>}
      {cancels && <p>Closing cancels the active Attempt, and an agent that works on it stops.</p>}
      <div className={cn('contents', acting.old && 'invisible')}>
        {stage && <p>Starts a new Attempt at the Stage {stage}.</p>}
        <Before {...action} />
        {reason && !told && <Reason text={reason} />}
      </div>
    </div>
  );
  return (
    <>
      <form
        className={cn('grid min-w-0 gap-2.5', toldFirst && 'border-t border-attention-border/60 pt-4')}
        onSubmit={(event) => {
          event.preventDefault();
          if (takesText && !hasField && !inPanel) {
            openField();
          } else if (cancels) {
            setAsking(true);
          } else {
            acting.run(action, place);
          }
        }}
      >
        {toldFirst && texts}
        {hasField && (
          <TextField
            name={idOf(action)}
            label={`${kind === 'resume' ? 'Note for the agent' : `Text for ${name}`}${required ? '' : ' (optional)'}`}
            required={required}
            value={text}
            onChange={(next) => acting.write(action, next)}
          />
        )}
        {admissible && !takesText && written && (
          <p className="text-sm text-muted-foreground">{name} takes no text now, so this one is not sent.</p>
        )}
        <div className={inPanel ? 'flex flex-wrap items-center gap-x-3.5 gap-y-2' : 'grid justify-items-start gap-1.5'}>
          <Button
            type="submit"
            variant={inPanel && kind === 'resume' ? 'primary' : 'outline'}
            disabled={!admissible || acting.old}
            // It is soon back, so it keeps the focus.
            focusableWhenDisabled={acting.old}
            aria-describedby={told && !acting.old ? `${id} ${told}` : id}
          >
            {name}
          </Button>
          {inPanel && takesText && !hasField && (
            <Button variant="ghost" className="text-primary" aria-label={`Add a note to ${name}`} onClick={openField}>
              Add a note
            </Button>
          )}
          {!toldFirst && texts}
        </div>
      </form>
      {kind === 'close' && (
        <Dialog
          title={`Close ${workItem.reference}?`}
          describedBy={meaning}
          open={asking}
          onClose={() => setAsking(false)}
        >
          <p id={meaning}>
            Closing cancels the active Attempt and stops any agent working on it. Reopening starts nothing; resuming
            begins a new Attempt.
          </p>
          <div className="flex flex-wrap justify-end gap-2">
            <Button onClick={() => setAsking(false)}>Keep open</Button>
            <Button
              disabled={acting.old}
              focusableWhenDisabled={acting.old}
              onClick={() => {
                setAsking(false);
                acting.run(action, place);
              }}
            >
              Close Work Item
            </Button>
          </div>
        </Dialog>
      )}
    </>
  );
}
