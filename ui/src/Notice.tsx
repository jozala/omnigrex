import type { ReactNode } from 'react';

export function Notice(props: { title: string; text?: string; role?: 'alert'; children?: ReactNode }) {
  return (
    <div className="notice" role={props.role}>
      <h2>{props.title}</h2>
      {props.text && <p>{props.text}</p>}
      {props.children}
    </div>
  );
}

/** Says why something could not be loaded. */
export function LoadingFailed({ title, reason }: { title: string; reason: string }) {
  return (
    <Notice role="alert" title={title} text={reason}>
      {/* Loading the whole page again also leads through the sign-in when that is what is missing. */}
      <button type="button" onClick={() => window.location.reload()}>
        Try again
      </button>
    </Notice>
  );
}
