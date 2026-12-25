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
        <p className="meaning">
          Commit <code title={review.commit}>{review.commit.slice(0, 12)}</code>
        </p>
      )}
      {review.comments && (
        <ul className="inline-comments">
          {review.comments.map((comment, index) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: a comment has no ID, and none moves.
            <li key={index}>
              <p className="meaning">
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
