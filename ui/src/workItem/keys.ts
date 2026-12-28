import type { TimelineEntry } from '../api/client';

/**
 * A key for each of entries that stays its own when others come before it, so that its address, the focus, and what a
 * person writes stay with it. Only an entry with a reference has a name, so the others go by their kind and time, and by
 * their order there.
 */
export function keysOf(entries: Pick<TimelineEntry, 'kind' | 'at' | 'reference'>[]): string[] {
  const seen = new Map<string, number>();
  return entries.map(({ kind, at, reference }) => {
    const name = reference ?? `${kind}-${at}`;
    const before = seen.get(name) ?? 0;
    seen.set(name, before + 1);
    return before === 0 ? name : `${name}-${before + 1}`;
  });
}
