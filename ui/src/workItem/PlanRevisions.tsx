import type { PlanRevision } from '../api/client';
import { cn } from '../components/cn';
import { aloneLink } from '../components/links';
import { At } from './At';
import { factName } from './Facts';

export function PlanRevisions({ revisions }: { revisions: PlanRevision[] }) {
  return (
    <section aria-labelledby="plan-revisions">
      <h2 id="plan-revisions" className={factName}>
        Plan revisions
      </h2>
      <ul>
        {revisions.map(({ reference, written_at, published }) => (
          <li key={reference} className="flex flex-wrap items-baseline gap-x-2.5">
            {/* Another one can follow at once, so each takes its height. */}
            <a href={`?plan=${reference}`} className={cn(aloneLink, 'my-0')}>
              Plan {reference}
            </a>
            <span className="text-sm text-muted-foreground">
              <At time={written_at} />
            </span>
            {published && <span className="text-sm text-success">Published</span>}
          </li>
        ))}
      </ul>
    </section>
  );
}
