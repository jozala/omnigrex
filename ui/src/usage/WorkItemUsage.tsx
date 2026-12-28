import type { StageUsage, Usage } from '../api/client';
import { factName } from '../workItem/Facts';
import { Cost, CostMeaning } from './Cost';
import { UsageTable } from './UsageTable';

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
        <div className="text-sm">
          <UsageTable
            of="Stage"
            tokens
            rows={[
              ...stages.map(({ stage, usage }) => ({ key: stage, name: stage, usage })),
              { key: 'in all', name: 'In all', usage },
            ]}
          />
        </div>
      </details>
    </section>
  );
}
