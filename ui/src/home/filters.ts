import type { WorkItem } from '../api/client.ts';

/** The states of the other Work Items, in the order in which Home offers them. */
export const otherStates = ['closed', 'completed', 'not_started', 'cancelled', 'dormant'] as const;

export type OtherState = (typeof otherStates)[number];

/** The orders of the other Work Items, the first one being that which Home begins with. */
export const orders = ['newest', 'oldest', 'title'] as const;

export type Order = (typeof orders)[number];

/** What a person chose on Home. `''` is every repository, or every Workflow. */
export type Filters = {
  repository: string;
  workflow: string;
  /** Whether "Needs you" shows only what involves the person. */
  mine: boolean;
  /** The state of the other Work Items that are shown, or `''` while they are not. */
  state: OtherState | '';
  order: Order;
};

/** Reads the filters of the address of the page. A state or an order that there is not is none. */
export function readFilters(search: string): Filters {
  const query = new URLSearchParams(search);
  return {
    repository: query.get('repository') ?? '',
    workflow: query.get('workflow') ?? '',
    mine: query.get('involving_me') === 'true',
    state: otherStates.find((state) => state === query.get('state')) ?? '',
    order: orders.find((order) => order === query.get('order')) ?? 'newest',
  };
}

/** The query of the address that keeps filters, or `''` for the ones that the page opens with. */
export function writeFilters({ repository, workflow, mine, state, order }: Filters): string {
  const query = new URLSearchParams({
    ...(repository && { repository }),
    ...(workflow && { workflow }),
    ...(mine && { involving_me: 'true' }),
    ...(state && { state }),
    ...(state && order !== 'newest' && { order }),
  });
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

/** The number of a reference, which grows with each new Work Item. */
const numberOf = ({ reference }: WorkItem) => Number(reference.replace('W-', ''));

const compare: Record<Order, (one: WorkItem, other: WorkItem) => number> = {
  newest: (one, other) => numberOf(other) - numberOf(one),
  oldest: (one, other) => numberOf(one) - numberOf(other),
  title: (one, other) => one.title.localeCompare(other.title),
};

/** The Work Items in order. */
export const sorted = (workItems: WorkItem[], order: Order) => workItems.toSorted(compare[order]);
