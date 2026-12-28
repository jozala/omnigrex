import type { StageUsage, Usage } from '../api/client';
import { factName } from '../workItem/Facts';
import { Cost, CostMeaning, UsageCells, UsageHeaders } from './figures';

/** What the Turns of a Work Item cost, and on request what they used, by Stage and in all (UI-Q34). */
export function WorkItemUsage({ usage, stages }: { usage: Usage; stages: StageUsage[] }) {
  return (
    <section aria-labelledby="usage" className="grid min-w-0 gap-1">
      <h2 id="usage" className={factName}>
        Usage
      </h2>
      <p className="font-medium">
        <Cost usage={usage} />
      </p>
      <div className="text-sm">
        <CostMeaning />
      </div>
      <details className="min-w-0">
        <summary className="cursor-pointer py-3 text-sm text-primary md:pointer-fine:py-1.5">Tokens by Stage</summary>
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
      </details>
    </section>
  );
}
