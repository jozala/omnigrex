import type { ReactNode } from 'react';
import type { WorkItem } from '../api/client';
import { LoadingFailed } from '../Notice';
import type { Loaded } from '../useLoaded';

/** The look of a list, and of the box around a table. */
export const box = 'rounded-lg border border-border bg-card';

/** Makes a link in a line high enough for a finger, without moving what stands around it. */
export const finger = '-my-3 inline-block py-3 md:pointer-fine:my-0 md:pointer-fine:py-0';

/** The title of a Work Item, which leads to its page. */
export function Title({ of, page = `/work-items/${of.reference}` }: { of: WorkItem; page?: string }) {
  return (
    <a href={page} className={`${finger} font-semibold text-foreground hover:underline`}>
      {of.title}
    </a>
  );
}

/** The heading of a part of Home, with how many Work Items it shows. */
export function PartHeading({ children, id, count }: { children: string; id: string; count: number }) {
  return (
    <h2 id={id} className="text-base font-semibold">
      {children} {count > 0 && <span className="font-normal text-muted-foreground">{count}</span>}
    </h2>
  );
}

type ListedProps = {
  of: Loaded<unknown>;
  /** What the list has, for a sentence such as "The Work Items could not be loaded". */
  what: string;
  /** Why the list shows nothing, if it does not. */
  empty: string | false;
  children: ReactNode;
};

/** A list, or why there is none. What was there before a later loading failed stays. */
export function Listed({ of, what, empty, children }: ListedProps) {
  return (
    <>
      {of.status === 'loading' && (
        <p role="status" className="text-muted-foreground">
          Loading…
        </p>
      )}
      {of.status === 'failed' && <LoadingFailed title={`${what} could not be loaded`} reason={of.reason} />}
      {of.status === 'loaded' && empty && <p className={`${box} p-4 text-muted-foreground md:px-5`}>{empty}</p>}
      {of.status !== 'loading' && !empty && children}
    </>
  );
}

/** Why a list shows none of its Work Items, of which there are `count`, or false when it shows some. */
export const whyEmpty = (shown: unknown[], count: number, without: string) =>
  shown.length === 0 && (count > 0 ? 'Nothing here matches the filters.' : without);
