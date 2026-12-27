import type { PlanRevision } from '../api/client';
import { At } from './At';

export function PlanRevisions({ revisions }: { revisions: PlanRevision[] }) {
  return (
    <section aria-labelledby="plan-revisions">
      <h2 id="plan-revisions">Plan revisions</h2>
      <ul className="plan-revisions">
        {revisions.map(({ reference, written_at, published }) => (
          <li key={reference}>
            <a href={`?plan=${reference}`}>Plan {reference}</a>
            <At time={written_at} />
            {published && <span className="published">Published</span>}
          </li>
        ))}
      </ul>
    </section>
  );
}
