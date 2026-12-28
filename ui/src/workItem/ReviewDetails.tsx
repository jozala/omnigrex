import type { Review } from '../api/client';
import { Markdown } from '../Markdown';
import { linesOf } from './lines';

export const verdicts: Record<Review['verdict'], string> = {
  approved: 'Approved',
  changes_requested: 'Changes requested',
  commented: 'Commented',
};

/** What a Review has besides its verdict and its text: the commit that it judged, and its inline comments. */
export function ReviewDetails({ review }: { review: Review }) {
  return (
    <>
      {review.commit && (
        <p className="text-muted-foreground">
          Commit <code title={review.commit}>{review.commit.slice(0, 12)}</code>
        </p>
      )}
      {review.comments && (
        <ul className="m-0 grid list-none gap-3 p-0">
          {review.comments.map((comment, index) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: a comment has no ID, and none moves.
            <li key={index} className="min-w-0 border-0 border-l-2 border-solid border-border pl-3">
              <p className="text-muted-foreground">
                <code>{comment.path}</code>, {linesOf(comment)}
              </p>
              <Markdown text={comment.text} />
            </li>
          ))}
        </ul>
      )}
    </>
  );
}
