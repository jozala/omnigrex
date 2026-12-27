import { Fragment } from 'react';
import type { RunningTurn } from '../api/client';

const statuses: Record<NonNullable<RunningTurn['tool']>['status'], string> = {
  running: 'running',
  succeeded: 'done',
  failed: 'failed',
};

/**
 * What the agent of each of turns does now (UI-Q23). `stage` is what the page shows as the Stage already. It changes with
 * every step, so it is no live region.
 */
export function Activity({ turns, stage }: { turns: RunningTurn[]; stage?: string }) {
  return turns.map((turn) => (
    <Fragment key={turn.stage}>
      {/* The spaces are for who hears the page or copies from it. */}{' '}
      <span className="activity">
        {turn.stage !== stage && <span>{turn.stage} </span>}
        {turn.tool && (
          <span className={turn.tool.status}>
            <code>{turn.tool.name}</code> {statuses[turn.tool.status]}{' '}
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
