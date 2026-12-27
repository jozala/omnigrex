import type { WorkItem, WorkItemState } from '../api/client.ts';

/** The filter for the state, which leaves the active Work Items unless it names one state. */
export type StateFilter = 'active' | WorkItemState;

/** What a person sees of the overview. `''` is every repository, or every Workflow. */
export type Filters = { state: StateFilter; repository: string; workflow: string };

/** How the page names each state, and what it means, in the order in which it offers them. */
export const states: Record<StateFilter, { label: string; meaning: string }> = {
  active: { label: 'Active', meaning: 'Running, waiting for input, or idle.' },
  running: { label: 'Running', meaning: 'A Stage runs or is queued.' },
  waiting_for_input: { label: 'Waiting for input', meaning: 'An agent asked a question and waits for an answer.' },
  idle: {
    label: 'Idle',
    meaning: 'Nothing runs or is queued until somebody, or a Work Item that this one started, starts the next Stage.',
  },
  human_handoff: {
    label: 'Human Handoff',
    meaning: 'Omnigrex stopped working on it, and a person has to take over.',
  },
  completed: { label: 'Completed', meaning: 'The Workflow ended with its result.' },
  cancelled: { label: 'Cancelled', meaning: 'The Workflow was cancelled before its end.' },
  closed: { label: 'Closed', meaning: 'Closed by a person, or after the change was merged.' },
  dormant: { label: 'Dormant', meaning: 'Reopened after it was closed, and nothing was started since.' },
  not_started: { label: 'Not started', meaning: 'No Workflow was started yet.' },
};

/** Reads the filters of the address of the page. A state that there is not is none. */
export function readFilters(search: string): Filters {
  const query = new URLSearchParams(search);
  const state = query.get('state') ?? '';
  return {
    state: Object.hasOwn(states, state) ? (state as StateFilter) : 'active',
    repository: query.get('repository') ?? '',
    workflow: query.get('workflow') ?? '',
  };
}

/** The query of the address that keeps filters, or `''` for the ones that the page opens with. */
export function writeFilters({ state, repository, workflow }: Filters): string {
  const query = new URLSearchParams();
  if (state !== 'active') {
    query.set('state', state);
  }
  if (repository) {
    query.set('repository', repository);
  }
  if (workflow) {
    query.set('workflow', workflow);
  }
  return query.size === 0 ? '' : `?${query}`;
}

/** Leaves the Work Items of the repository and the Workflow of filters. */
export function narrow(workItems: WorkItem[], { repository, workflow }: Filters): WorkItem[] {
  return workItems.filter(
    (item) => (!repository || item.repository === repository) && (!workflow || item.workflow === workflow),
  );
}

/** The values to offer in a filter: the ones that the listed Work Items have, and the selected one. */
export function choices(values: (string | undefined)[], selected: string): string[] {
  return [...new Set([...values, selected])].filter((value) => value !== undefined && value !== '').sort() as string[];
}
