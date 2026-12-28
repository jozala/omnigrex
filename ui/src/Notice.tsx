import type { ReactNode } from 'react';
import { Button } from './components/ui/button';

export function Notice(props: { title: string; text?: string; role?: 'alert'; children?: ReactNode }) {
  return (
    <div
      className="grid justify-items-start gap-3 rounded-lg border border-border bg-card p-4 md:p-5"
      role={props.role}
    >
      <h2 className="text-base font-semibold">{props.title}</h2>
      {props.text && <p className="wrap-anywhere">{props.text}</p>}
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
