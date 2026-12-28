import type { PlanRevision } from '../api/client';
import { At } from './At';
import { factName } from './Facts';

export function PlanRevisions({ revisions }: { revisions: PlanRevision[] }) {
  return (
    <section aria-labelledby="plan-revisions">
      <h2 id="plan-revisions" className={factName}>
        Plan revisions
      </h2>
      <ul className="m-0 list-none p-0">
        {revisions.map(({ reference, written_at, published }) => (
          <li key={reference} className="flex flex-wrap gap-x-2.5">
            <a href={`?plan=${reference}`}>Plan {reference}</a>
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
