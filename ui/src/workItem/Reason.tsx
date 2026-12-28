import { TriangleAlert } from 'lucide-react';
import { cn } from '../components/cn';
import { Words } from '../Markdown';

/** Why something is so. Omnigrex gives its reasons as the end of a sentence. */
export function Reason({ id, text, className }: { id?: string; text: string; className?: string }) {
  return (
    <p id={id} className={cn('min-w-0 text-sm text-muted-foreground wrap-anywhere first-letter:uppercase', className)}>
      <Words text={text} />
    </p>
  );
}

/** What to know before an action or a Review: that it stops work or starts another Stage, and what it waits for. */
export function Before({ warning, note }: { warning?: string; note?: string }) {
  return (
    <>
      {warning && (
        <div className="flex gap-2 text-attention">
          <TriangleAlert className="mt-1 size-3.5 shrink-0" />
          <Reason text={warning} className="text-attention" />
        </div>
      )}
      {note && <Reason text={note} />}
    </>
  );
}
