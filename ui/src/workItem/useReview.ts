import { useState } from 'react';
import { type ActionList, api, type Review, type ReviewSubmission, type WorkItem } from '../api/client';
import { type Loaded, latest } from '../useLoaded';
import { type Decision, useWrites } from '../writes';
import type { Place } from './useActing';

/** A comment as it is written. `id` tells it from the others. */
export type LineComment = { id: number; path: string; line: string; text: string };

/**
 * A Review as it is written, and the commit that it judges: the one that the page showed when the person began, or none
 * without a Change Proposal. `refused` is what the page knew when they sent a Review that Omnigrex refused. `offered` is
 * what the Change Proposal had once the page was read after that, if it is another commit. The Review only gets that one
 * by the button that names it.
 */
type Draft = {
  /** Whether the person wrote or chose something in it, and not only the page a verdict. */
  begun: boolean;
  verdict?: Review['verdict'];
  text: string;
  comments: LineComment[];
  commit?: string;
  refused?: Loaded<ActionList>;
  offered?: { commit?: string };
};

const empty: Draft = { begun: false, text: '', comments: [] };

/** What the person wrote, which is the same when the page only learned of another commit. */
const written = ({ verdict, text, comments }: Draft) => JSON.stringify([verdict, text, comments]);

export type Reviewing = ReturnType<typeof useReview>;

/**
 * The Review of the Change Proposal that a person writes (UI-Q26). It stays when its dialog is closed, and when the Change
 * Proposal goes, and is of the commit that they saw then: after a new commit, Omnigrex refuses it, and the button to submit
 * it names the new one, so that the person decides.
 */
export function useReview(
  workItem: WorkItem | undefined,
  actions: Loaded<ActionList>,
  /** Whether actions is from before the Work Item changed. */
  old: boolean,
  readAgain: () => void,
) {
  const { sending, submit } = useWrites();
  const [{ draft, open }, setShown] = useState({ draft: empty, open: false });
  // Where the person opened the dialog, and what became of the Review that they sent since.
  const [place, setPlace] = useState<Place>('column');
  const [decision, setDecision] = useState<Decision>();
  const list = latest(actions);
  const { review_commit: commit, review_unavailable: unavailable } = list ?? {};
  const against = reasonAgainst(actions);
  const setDraft = (changed: (before: Draft) => Draft) =>
    setShown((before) => ({ ...before, draft: changed(before.draft) }));
  if (draft.refused && draft.refused !== actions && actions.status === 'loaded' && !unavailable) {
    // Whatever the refusal was about, the person learns of the new commit here. A later one waits for the next refusal.
    setDraft((now) => ({ ...now, refused: undefined, offered: commit === now.commit ? undefined : { commit } }));
  }
  const change = (changed: Partial<Draft>) =>
    setDraft((before) => ({ ...before, begun: true, commit: before.begun ? before.commit : commit, ...changed }));

  async function give() {
    const { verdict, text, comments } = draft;
    const { commit: judged } = draft.offered ?? (draft.begun ? draft : { commit });
    if (workItem === undefined || verdict === undefined || old) {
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
        params: { path: { reference: workItem.reference }, header: { 'Idempotency-Key': key } },
        body,
      }),
    );
    if (decided === undefined) {
      return;
    }
    setDecision(decided);
    const refused = decided.status === 'refused' ? actions : undefined;
    // What was written since the click was not sent.
    setShown((now) =>
      decided.status === 'accepted' && written(now.draft) === written(draft)
        ? { draft: empty, open: false }
        : { ...now, draft: { ...now.draft, begun: true, commit: judged, refused, offered: undefined } },
    );
    if (decided.status !== 'failed') {
      readAgain();
    }
  }

  const { begun } = draft;
  return {
    sending,
    decision: sending ? undefined : decision,
    place,
    draft,
    /** Whether the person began one. */
    begun,
    open,
    /** Whether the page shows how to give one: not while nobody works on what it says, unless the person began it. */
    offered: begun || (workItem?.state !== 'closed' && (commit !== undefined || unavailable !== undefined)),
    /** Whether a Review would do something now. */
    starts: commit !== undefined && !!list?.review_starts?.some(({ reason }) => !reason),
    /** Whether nobody can tell that now, though the Workflow can be read. */
    unknown: unavailable !== undefined && !list?.unavailable,
    /** Why none can be given now. */
    hindered: against && old && actions.status === 'failed' ? notKnown : against,
    /** Whether what a Review would do is from before the Work Item changed. None is submitted then. */
    old,
    /** Whether that is read again, and nothing went wrong with it. */
    reading: old && actions.status !== 'failed',
    show: (from: Place, verdict?: Review['verdict']) => {
      setPlace(from);
      setDecision(undefined);
      setShown((before) => ({ ...before, open: true }));
      if (verdict) {
        // Before the person did something, that is no draft.
        setDraft((before) => ({ ...before, verdict }));
      }
    },
    close: () => setShown((before) => ({ ...before, open: false })),
    change,
    changeComment: (id: number, changed: Partial<LineComment>) =>
      change({ comments: draft.comments.map((comment) => (comment.id === id ? { ...comment, ...changed } : comment)) }),
    give,
  };
}

const notKnown = 'What you can do now is not known, and so is the commit that a Review judges.';

function reasonAgainst(actions: Loaded<ActionList>): string | undefined {
  if (actions.status === 'loading') {
    return 'What you can do is still loading.';
  }
  const list = latest(actions);
  if (list === undefined) {
    return notKnown;
  }
  return (
    list.review_unavailable ?? (list.review_commit === undefined ? 'There is no commit to review now.' : undefined)
  );
}
