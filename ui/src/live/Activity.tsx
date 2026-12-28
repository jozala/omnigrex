import { Fragment } from 'react';
import type { RunningTurn } from '../api/client';

/** The words tell how the tool goes, and the colour only helps to find them. */
const statuses: Record<NonNullable<RunningTurn['tool']>['status'], { name: string; colour?: string }> = {
  running: { name: 'running', colour: 'text-success' },
  succeeded: { name: 'done' },
  failed: { name: 'failed', colour: 'text-destructive' },
};

/**
 * What the agent of each of turns does now (UI-Q23). `stage` is what the page shows as the Stage already. It changes with
 * every step, so it is no live region.
 */
export function Activity({ turns, stage }: { turns: RunningTurn[]; stage?: string }) {
  return turns.map((turn) => (
    <Fragment key={turn.stage}>
      {/* The spaces are for who hears the page or copies from it. */}{' '}
      {/* A short one stays on its lines in a table, whose other columns are wide. */}
      <span className="flex min-w-28 flex-wrap gap-x-2 text-sm text-muted-foreground *:min-w-0">
        {turn.stage !== stage && <span>{turn.stage} </span>}
        {turn.tool && (
          <span className={statuses[turn.tool.status].colour}>
            <code>{turn.tool.name}</code> {statuses[turn.tool.status].name}{' '}
          </span>
        )}
        {turn.steps_used !== undefined && (
          <span>
            {turn.step_limit === undefined
              ? `${turn.steps_used} ${turn.steps_used === 1 ? 'step' : 'steps'}`
              : `${turn.steps_used} of ${turn.step_limit} steps`}
          </span>
        )}
      </span>
    </Fragment>
  ));
}
