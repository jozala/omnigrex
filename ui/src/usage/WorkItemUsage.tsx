import type { StageUsage, Usage } from '../api/client';
import { CostMeaning, UsageCells, UsageHeaders } from './figures';

/** What the Turns of a Work Item used, by Stage and in all (UI-Q34). */
export function WorkItemUsage({ usage, stages }: { usage: Usage; stages: StageUsage[] }) {
  return (
    <section aria-labelledby="usage">
      <h2 id="usage">Usage</h2>
      <CostMeaning />
      <div className="table">
        <table className="work-items">
          <thead>
            <tr>
              <th scope="col">Stage</th>
              <UsageHeaders />
            </tr>
          </thead>
          <tbody>
            {stages.map(({ stage, usage }) => (
              <tr key={stage}>
                <th scope="row">{stage}</th>
                <UsageCells usage={usage} />
              </tr>
            ))}
            <tr className="total">
              <th scope="row">In all</th>
              <UsageCells usage={usage} />
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  );
}
