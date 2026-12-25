import { useState } from 'react';
import { api, type Review, type ReviewSubmission } from '../api/client';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import { notBlank } from '../notBlank';
import { useWrites } from '../writes';

const verdicts: [Review['verdict'], string][] = [
  ['approved', 'Approve'],
  ['changes_requested', 'Request changes'],
  ['commented', 'Only comment'],
];

/** A comment as it is written. `id` tells it from the others. */
type LineComment = { id: number; path: string; line: string; text: string };

/** A Review as it is written, and the commit that the page showed when the person began. */
type Draft = { verdict?: Review['verdict']; text: string; comments: LineComment[]; began?: string };

const empty: Draft = { text: '', comments: [] };

type Props = {
  reference: string;
  /** The commit that a Review judges now, if there is a Change Proposal. */
  commit?: string;
  /** Why nobody can tell which commit that is. */
  unknown?: string;
  /** Reads the page again. */
  readAgain: () => void;
};

/**
 * The form for a Review of the Change Proposal (UI-Q26). There is none without a Change Proposal, but a Review that a
 * person began stays when the Change Proposal goes.
 */
export function ReviewForm({ reference, commit, unknown, readAgain }: Props) {
  const { sending, decision, submit } = useWrites();
  const [draft, setDraft] = useState(empty);
  if (draft === empty && (unknown || commit === undefined)) {
    // The outcome of the Review that was sent last stays, though there may be nothing to review any more.
    return unknown || decision ? (
      <section>
        <h2>Give a Review</h2>
        {unknown && (
          <p className="meaning reason">
            <Words text={unknown} />
          </p>
        )}
        <Decided sending={sending} decision={decision} />
      </section>
    ) : null;
  }
  // The person saw no other commit than the one from when they began.
  const judged = unknown ? draft.began : commit;
  const change = (changed: Partial<Draft>) =>
    setDraft((before) => ({ ...before, began: before === empty ? commit : before.began, ...changed }));
  const changeComment = (id: number, changed: Partial<LineComment>) =>
    change({ comments: draft.comments.map((comment) => (comment.id === id ? { ...comment, ...changed } : comment)) });

  async function give() {
    const { verdict, text, comments } = draft;
    if (verdict === undefined) {
      return;
    }
    const body: ReviewSubmission = {
      verdict,
      text,
      ...(judged && { commit: judged }),
      comments: comments.map(({ path, line, text }) => {
        return { path: path.trim(), start_line: Number(line), line: Number(line), side: 'after', text };
      }),
    };
    const decided = await submit(body, (key) =>
      api.POST('/api/work-items/{reference}/reviews', {
        params: { path: { reference }, header: { 'Idempotency-Key': key } },
        body,
      }),
    );
    if (decided?.status === 'accepted') {
      // What was written since the click was not sent.
      setDraft((now) => (now === draft ? empty : now));
    }
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }

  return (
    <section>
      <form
        className="review-form"
        aria-labelledby="give-review"
        onSubmit={(event) => {
          event.preventDefault();
          give();
        }}
      >
        <h2 id="give-review">Give a Review</h2>
        {unknown ? (
          <p className="meaning reason">
            <Words text={unknown} />
          </p>
        ) : commit ? (
          <p className="meaning">
            Of the commit <Commit commit={commit} />
            {draft !== empty && draft.began !== commit && (
              <strong>
                , which is newer than <Commit commit={draft.began} />, the one from when you began
              </strong>
            )}
          </p>
        ) : (
          <p className="meaning">There is no Change Proposal now, so this Review stands in the timeline alone.</p>
        )}
        <fieldset className="verdicts">
          <legend>Verdict</legend>
          {verdicts.map(([verdict, label]) => (
            <label key={verdict}>
              <input
                type="radio"
                name="verdict"
                required
                checked={draft.verdict === verdict}
                onChange={() => change({ verdict })}
              />
              {label}
            </label>
          ))}
        </fieldset>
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
        <Decided sending={sending} decision={decision} />
        <button type="submit">Submit the Review</button>
      </form>
    </section>
  );
}

function Commit({ commit }: { commit?: string }) {
  return commit ? <code title={commit}>{commit.slice(0, 12)}</code> : 'none';
}
