import { Words } from '../Markdown';

/** What to know before an action or a Review: that it stops work or starts another Stage, and what it waits for. */
export function Before({ warning, note }: { warning?: string; note?: string }) {
  return (
    <>
      {warning && (
        <span className="reason warning">
          <Words text={warning} />
        </span>
      )}
      {warning && note && ' '}
      {note && (
        <span className="meaning reason">
          <Words text={note} />
        </span>
      )}
    </>
  );
}
