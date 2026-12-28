import { useId, useRef } from 'react';
import { doAgain } from '../again';
import type { ActionList, Review, WorkItem } from '../api/client';
import { cn } from '../components/cn';
import { Dialog } from '../components/Dialog';
import { fieldLook, labelLook, TextField } from '../components/TextField';
import { Button } from '../components/ui/button';
import { Decided } from '../Decided';
import { useNotBlank } from '../notBlank';
import { type Loaded, latest } from '../useLoaded';
import { ActionsRead, ReadAgain } from './ReadAgain';
import { Before, Reason } from './Reason';
import type { Place } from './useActing';
import type { LineComment, Reviewing } from './useReview';

const verdicts: [Review['verdict'], string][] = [
  ['approved', 'Approve'],
  ['changes_requested', 'Request changes'],
  ['commented', 'Only comment'],
];

/** Opens the dialog of the Review, or says why none can be given now. */
export function GiveReview({ review, place }: { review: Reviewing; place: Place }) {
  const id = useId();
  const { hindered, begun, reading } = review;
  return (
    <div className="grid justify-items-start gap-1.5">
      {/* One that the person began waits there, whatever happened since. */}
      <Button
        disabled={!!hindered && !begun}
        aria-describedby={hindered && !reading ? id : undefined}
        onClick={() => review.show(place)}
      >
        Give a Review
      </Button>
      {hindered && <Reason id={id} text={hindered} className={cn(reading && 'invisible')} />}
    </div>
  );
}

type Props = {
  workItem: WorkItem;
  /** What is possible now, with the commit that a Review judges, if there is a Change Proposal. */
  actions: Loaded<ActionList>;
  review: Reviewing;
  /** Reads the page again. */
  readAgain: () => void;
};

/** The Review in its dialog, which leaves the page as it is behind it. What the person wrote stays when they close it. */
export function ReviewDialog({ review, ...props }: Props) {
  return (
    <Dialog title="Give a Review" open={review.open} onClose={review.close}>
      <ReviewForm {...props} review={review} />
    </Dialog>
  );
}

/**
 * Each verdict tells what it starts before the person sends it, and the form tells once when no agent reads any Review.
 * After the Work Item changed, the form waits until that is read again.
 */
function ReviewForm({ workItem, actions, review, readAgain }: Props) {
  const {
    review_commit: commit,
    review_unavailable: unavailable,
    review_starts: starts,
    review_unread: unread = workItem.state === 'closed'
      ? 'The Work Item is closed, so no agent works on this Review until it is reopened.'
      : '',
  } = latest(actions) ?? {};
  const id = useId();
  const { draft, begun, change, old } = review;
  // What was so before the Work Item changed keeps its place while it is read again, and goes when that fails.
  const past = old && 'invisible';
  const known = !old || review.reading;
  const startOf = (verdict?: Review['verdict']) => starts?.find((start) => start.verdict === verdict);
  const chosen = startOf(draft.verdict);
  return (
    <form
      className="grid min-w-0 gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        review.give();
      }}
    >
      <div className="grid gap-1">
        {unavailable ? (
          known && <Reason text={unavailable} className={cn(past)} />
        ) : (
          <Judged
            judged={begun ? draft.commit : commit}
            commit={(draft.offered ?? { commit }).commit}
            offered={draft.offered !== undefined}
          />
        )}
        {known && unread && <Reason text={unread} className={cn(past)} />}
      </div>
      {old && <ActionsRead actions={actions} readAgain={readAgain} />}
      <fieldset aria-labelledby={`${id}verdict`} className="grid min-w-0 gap-1">
        <ReadAgain reading={review.reading} text="Loading what each starts…">
          <span id={`${id}verdict`} className="font-medium">
            Verdict
          </span>
        </ReadAgain>
        {verdicts.map(([verdict, label]) => {
          const starting = known ? startOf(verdict) : undefined;
          return (
            <div key={verdict} className="min-w-0">
              <label className="flex min-h-11 w-fit cursor-pointer items-center gap-2.5 md:pointer-fine:min-h-8">
                <input
                  type="radio"
                  name="verdict"
                  required
                  className="size-4 accent-primary"
                  checked={draft.verdict === verdict}
                  onChange={() => change({ verdict })}
                  aria-describedby={starting && !old ? `${id}${verdict}` : undefined}
                />
                {label}
              </label>
              {starting && (
                <div id={`${id}${verdict}`} className={cn('grid gap-1 pb-1.5 pl-6.5', past)}>
                  {starting.warning || starting.note ? (
                    <Before {...starting} />
                  ) : (
                    <p className="text-sm text-muted-foreground wrap-anywhere">
                      {starting.stage ? `Starts the Stage ${starting.stage}.` : 'Starts nothing now.'}
                    </p>
                  )}
                </div>
              )}
            </div>
          );
        })}
      </fieldset>
      {known && starts?.some(({ note }) => note) && (
        <p className={cn('text-sm text-muted-foreground', past)}>{doAgain(workItem.merged)}</p>
      )}
      {known && chosen?.reason && !unread && (
        <Reason text={`${chosen.reason} An agent that runs later reads the Review.`} className={cn(past)} />
      )}
      <TextField label="Text" rows={4} value={draft.text} onChange={(text) => change({ text })} />
      {draft.comments.map((comment) => (
        <OnLine
          key={comment.id}
          comment={comment}
          onChange={(changed) => review.changeComment(comment.id, changed)}
          onRemove={() => change({ comments: draft.comments.filter(({ id }) => id !== comment.id) })}
        />
      ))}
      <Button
        className="justify-self-start"
        onClick={() =>
          change({
            comments: [...draft.comments, { id: (draft.comments.at(-1)?.id ?? 0) + 1, path: '', line: '', text: '' }],
          })
        }
      >
        Add a comment on a line
      </Button>
      <Decided sending={review.sending} decision={review.decision} workItem={workItem} />
      <div className="flex flex-wrap justify-end gap-2">
        <Button onClick={review.close}>Back</Button>
        <Button type="submit" variant="primary" disabled={old} focusableWhenDisabled={old}>
          Submit the Review
          {draft.offered && (draft.offered.commit ? ` of ${draft.offered.commit.slice(0, 12)}` : ' without a commit')}
        </Button>
      </div>
    </form>
  );
}

type OnLineProps = {
  comment: LineComment;
  onChange: (changed: Partial<LineComment>) => void;
  onRemove: () => void;
};

function OnLine({ comment, onChange, onRemove }: OnLineProps) {
  const file = useRef<HTMLInputElement>(null);
  useNotBlank(file);
  return (
    <fieldset className="grid min-w-0 grid-cols-[minmax(0,1fr)_6rem] gap-3 border-t border-border pt-4">
      <legend className="sr-only">On a line of the new file</legend>
      <label className={labelLook}>
        File
        <input
          ref={file}
          type="text"
          required
          autoCapitalize="none"
          spellCheck={false}
          placeholder="docs/greeting.md"
          className={fieldLook}
          value={comment.path}
          onChange={(event) => onChange({ path: event.target.value })}
        />
      </label>
      <label className={labelLook}>
        Line
        <input
          type="number"
          required
          min={1}
          className={fieldLook}
          value={comment.line}
          onChange={(event) => onChange({ line: event.target.value })}
        />
      </label>
      <div className="col-span-full">
        <TextField label="Comment" required value={comment.text} onChange={(text) => onChange({ text })} />
      </div>
      <Button className="col-span-full justify-self-start" onClick={onRemove}>
        Remove
      </Button>
    </fieldset>
  );
}

/**
 * Which commit the Review judges, and what the Change Proposal has now, if that is something else. Once the button offers
 * that, a screen reader says it, too.
 */
function Judged({ judged, commit, offered }: { judged?: string; commit?: string; offered: boolean }) {
  const now = judged !== commit && (
    <strong>
      {commit === undefined ? (
        'There is no Change Proposal now.'
      ) : (
        <>
          The Change Proposal is at <Commit commit={commit} />
          {judged && (
            <>
              , which is newer than <Commit commit={judged} />
            </>
          )}
          .
        </>
      )}
    </strong>
  );
  return (
    <p className="text-sm text-muted-foreground">
      {judged ? (
        <>
          Of the commit <Commit commit={judged} />
          {now && ', the one that you saw.'}
        </>
      ) : now ? (
        'Of no commit, since you saw no Change Proposal.'
      ) : (
        'There is no Change Proposal now, so this Review stands in the timeline alone.'
      )}{' '}
      {!offered && now}
      {/* A screen reader tells what comes into a region that is there already. */}
      <span aria-live="polite">{offered && now}</span>
    </p>
  );
}

function Commit({ commit }: { commit: string }) {
  return <code title={commit}>{commit.slice(0, 12)}</code>;
}
