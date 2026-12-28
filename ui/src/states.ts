import type { WorkItemState } from './api/client.ts';

/** How the pages name each state, and what it means. */
export const states: Record<WorkItemState, { label: string; meaning: string }> = {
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
