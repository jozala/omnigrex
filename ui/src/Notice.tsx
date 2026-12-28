import type { ReactNode } from 'react';
import { Button } from './components/ui/button';
import { Words } from './Markdown';

type Props = {
  title: string;
  text?: string;
  /** Why something is so, as Omnigrex gives it, which is the end of a sentence. */
  reason?: string;
  role?: 'alert';
  children?: ReactNode;
};

/** What went wrong or needs a word in place of contents. */
export function Notice(props: Props) {
  return (
    <div
      className="grid justify-items-start gap-3 rounded-lg border border-border bg-card p-4 md:p-5"
      role={props.role}
    >
      <h2 className="text-base font-semibold">{props.title}</h2>
      {props.text && <p>{props.text}</p>}
      {props.reason && (
        <p className="first-letter:uppercase">
          <Words text={props.reason} />
        </p>
      )}
      {props.children}
    </div>
  );
}

/** Says why something could not be loaded. `again` loads it again and leaves what the person wrote on the page. */
export function LoadingFailed({ title, reason, again }: { title: string; reason: string; again?: () => void }) {
  return (
    <Notice role="alert" title={title} text={reason}>
      {/* Loading the whole page again also leads through the sign-in when that is what is missing. */}
      <Button onClick={again ?? (() => window.location.reload())}>Try again</Button>
    </Notice>
  );
}
