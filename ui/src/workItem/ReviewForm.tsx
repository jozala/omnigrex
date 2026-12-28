import { useId, useState } from 'react';
import { doAgain } from '../again';
import { type ActionList, api, type Review, type ReviewSubmission, type WorkItem } from '../api/client';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import { notBlank } from '../notBlank';
import { type Loaded, latest } from '../useLoaded';
import { useWrites } from '../writes';
import { Before } from './Before';

const verdicts: [Review['verdict'], string][] = [
  ['approved', 'Approve'],
  ['changes_requested', 'Request changes'],
  ['commented', 'Only comment'],
];

/** A comment as it is written. `id` tells it from the others. */
type LineComment = { id: number; path: string; line: string; text: string };

/**
 * A Review as it is written, and the commit that it judges: the one that the page showed when the person began, or none
 * without a Change Proposal. `refused` is what the page knew when they sent a Review that Omnigrex refused. `offered` is
 * what the Change Proposal had once the page was read after that, if it is another commit. The Review only gets that one
 * by the button that names it.
 */
type Draft = {
  verdict?: Review['verdict'];
  text: string;
  comments: LineComment[];
  commit?: string;
  refused?: Loaded<ActionList>;
  offered?: { commit?: string };
};

const empty: Draft = { text: '', comments: [] };

/** What the person wrote, which is the same when the page only learned of another commit. */
const written = ({ verdict, text, comments }: Draft) => JSON.stringify([verdict, text, comments]);

type Props = {
  workItem: WorkItem;
  /** What is possible now, with the commit that a Review judges, if there is a Change Proposal. */
  actions: Loaded<ActionList>;
  /** Reads the page again. */
  readAgain: () => void;
};

/**
 * The form for a Review of the Change Proposal (UI-Q26). There is none without a Change Proposal, but a Review that a
 * person began stays when the Change Proposal goes, and is of the commit that they saw then: after a new commit, Omnigrex
 * refuses it, and the button to submit it names the new one, so that the person decides. There is none on a closed Work
 * Item either, but the one that they began. Each verdict tells what it starts before the person sends it, and the form
 * tells once when no agent reads any Review.
 */
export function ReviewForm({ workItem, actions, readAgain }: Props) {
  // Nobody works on what a Review of a closed Work Item says.
  const closed = workItem.state === 'closed';
  const {
    review_commit: commit,
    review_unavailable: unavailable,
    review_starts: starts,
    review_unread: unread = closed
      ? 'The Work Item is closed, so no agent works on this Review until it is reopened.'
      : '',
  } = latest(actions) ?? {};
  const id = useId();
  const { sending, decision, submit } = useWrites();
  const [draft, setDraft] = useState(empty);
  // Without a form, nobody needs to know why there is none of a commit.
  const unknown = closed && draft === empty ? undefined : unavailable;
  if (draft === empty && (closed || unknown || commit === undefined)) {
    // The outcome of the Review that was sent last stays, though there may be nothing to review any more.
    return unknown || decision ? (
      <section className="grid min-w-0 gap-3">
        <h2 className="text-base font-semibold">Give a Review</h2>
        {unknown && (
          <p className="meaning reason">
            <Words text={unknown} />
          </p>
        )}
        <Decided sending={sending} decision={decision} workItem={workItem} />
      </section>
    ) : null;
  }
  if (draft.refused && draft.refused !== actions && actions.status === 'loaded' && !unknown) {
    // Whatever the refusal was about, the person learns of the new commit here. A later one waits for the next refusal.
    setDraft({ ...draft, refused: undefined, offered: commit === draft.commit ? undefined : { commit } });
  }
  const startOf = (verdict?: Review['verdict']) => starts?.find((start) => start.verdict === verdict);
  const chosen = startOf(draft.verdict);
  const change = (changed: Partial<Draft>) =>
    setDraft((before) => ({ ...before, commit: before === empty ? commit : before.commit, ...changed }));
  const changeComment = (id: number, changed: Partial<LineComment>) =>
    change({ comments: draft.comments.map((comment) => (comment.id === id ? { ...comment, ...changed } : comment)) });

  async function give() {
    const { verdict, text, comments } = draft;
    const { commit } = draft.offered ?? draft;
    if (verdict === undefined) {
      return;
    }
    const body: ReviewSubmission = {
      verdict,
      text,
      ...(commit && { commit }),
      comments: comments.map(({ path, line, text }) => {
        return { path: path.trim(), start_line: Number(line), line: Number(line), side: 'after', text };
      }),
    };
    const decided = await submit(body, (key) =>
      api.POST('/api/work-items/{reference}/reviews', {
        params: { path: { reference: workItem.reference }, header: { 'Idempotency-Key': key } },
        body,
      }),
    );
    if (decided === undefined) {
      return;
    }
    const refused = decided.status === 'refused' ? actions : undefined;
    // What was written since the click was not sent.
    setDraft((now) =>
      decided.status === 'accepted' && written(now) === written(draft)
        ? empty
        : { ...now, commit, refused, offered: undefined },
    );
    if (decided.status !== 'failed') {
      readAgain();
    }
  }

  return (
    <section className="grid min-w-0 gap-3">
      <form
        className="review-form"
        aria-labelledby="give-review"
        onSubmit={(event) => {
          event.preventDefault();
          give();
        }}
      >
        <h2 id="give-review" className="text-base font-semibold">
          Give a Review
        </h2>
        {unknown ? (
          <p className="meaning reason">
            <Words text={unknown} />
          </p>
        ) : (
          <Judged
            judged={draft === empty ? commit : draft.commit}
            commit={(draft.offered ?? { commit }).commit}
            offered={draft.offered !== undefined}
          />
        )}
        {unread && (
          <p className="meaning reason">
            <Words text={unread} />
          </p>
        )}
        <fieldset className="verdicts">
          <legend>Verdict</legend>
          {verdicts.map(([verdict, label]) => {
            const starting = startOf(verdict);
            return (
              <div key={verdict}>
                <label>
                  <input
                    type="radio"
                    name="verdict"
                    required
                    checked={draft.verdict === verdict}
                    onChange={() => change({ verdict })}
                    aria-describedby={starting && `${id}${verdict}`}
                  />
                  {label}
                </label>
                {starting && (
                  <span id={`${id}${verdict}`} className={starting.warning || starting.note ? 'before' : 'meaning'}>
                    {starting.warning || starting.note ? (
                      <Before {...starting} />
                    ) : starting.stage ? (
                      `Starts the Stage ${starting.stage}.`
                    ) : (
                      'Starts nothing now.'
                    )}
                  </span>
                )}
              </div>
            );
          })}
        </fieldset>
        {starts?.some(({ note }) => note) && <p className="meaning">{doAgain(workItem.merged)}</p>}
        {chosen?.reason && !unread && (
          <p className="meaning reason">
            <Words text={chosen.reason} /> An agent that runs later reads the Review.
          </p>
        )}
        <label>
          Text
          <textarea rows={4} value={draft.text} onChange={(event) => change({ text: event.target.value })} />
        </label>
        {draft.comments.map((comment) => (
          <fieldset key={comment.id} className="line-comment">
            <legend>On a line of the new file</legend>
            <label>
              File
              <input
                type="text"
                required
                autoCapitalize="none"
                spellCheck={false}
                placeholder="docs/greeting.md"
                value={comment.path}
                onChange={(event) => {
                  notBlank(event);
                  changeComment(comment.id, { path: event.target.value });
                }}
              />
            </label>
            <label>
              Line
              <input
                type="number"
                required
                min={1}
                value={comment.line}
                onChange={(event) => changeComment(comment.id, { line: event.target.value })}
              />
            </label>
            <label className="wide">
              Comment
              <textarea
                rows={3}
                required
                value={comment.text}
                onChange={(event) => {
                  notBlank(event);
                  changeComment(comment.id, { text: event.target.value });
                }}
              />
            </label>
            <button
              type="button"
              onClick={() => change({ comments: draft.comments.filter(({ id }) => id !== comment.id) })}
            >
              Remove
            </button>
          </fieldset>
        ))}
        <button
          type="button"
          onClick={() =>
            change({
              comments: [...draft.comments, { id: (draft.comments.at(-1)?.id ?? 0) + 1, path: '', line: '', text: '' }],
            })
          }
        >
          Add a comment on a line
        </button>
        <Decided sending={sending} decision={decision} workItem={workItem} />
        <button type="submit">
          Submit the Review
          {draft.offered && (draft.offered.commit ? <> of {draft.offered.commit.slice(0, 12)}</> : ' without a commit')}
        </button>
      </form>
    </section>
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
    <p className="meaning">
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
