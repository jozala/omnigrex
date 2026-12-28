import { TriangleAlert } from 'lucide-react';
import { cn } from '../components/cn';
import { Words } from '../Markdown';

/**
 * For what the page read of the actions: while that is read again after the Work Item changed, it keeps its place, but
 * nobody sees it. An element around it has `data-reading` then.
 */
export const ofNow = 'in-data-reading:invisible';

/** Why something is so. Omnigrex gives its reasons as the end of a sentence. */
export function Reason({ id, text, className }: { id?: string; text: string; className?: string }) {
  return (
    <p id={id} className={cn('min-w-0 text-sm text-muted-foreground wrap-anywhere first-letter:uppercase', className)}>
      {/* Not the paragraph, since what refers to an invisible element is still described by it. */}
      <span className={ofNow}>
        <Words text={text} />
      </span>
    </p>
  );
}

/** What to know before an action or a Review: that it stops work or starts another Stage, and what it waits for. */
export function Before({ warning, note }: { warning?: string; note?: string }) {
  return (
    <>
      {warning && (
        <div className="flex gap-2 text-attention">
          <TriangleAlert className={cn('mt-1 size-3.5 shrink-0', ofNow)} />
          <Reason text={warning} className="text-attention" />
        </div>
      )}
      {note && <Reason text={note} />}
    </>
  );
}
