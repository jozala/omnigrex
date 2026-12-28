import type { WorkItem } from '../api/client';
import { finger } from './links';

type Props = { of: Pick<WorkItem, 'reference' | 'title'>; page?: string };

/** The title of a Work Item, which leads to its page. */
export function Title({ of, page = `/work-items/${of.reference}` }: Props) {
  return (
    <a href={page} className={`${finger} font-semibold text-foreground hover:underline`}>
      {of.title}
    </a>
  );
}
