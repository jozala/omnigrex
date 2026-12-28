import { useCallback, useSyncExternalStore } from 'react';
import { type Filters, readFilters, writeFilters } from './filters';

const addressChanged = 'popstate';

/**
 * The filters in the address of the page, so that a person can keep or send it, and how to change some of them. Back and
 * Forward go through the changes.
 */
export function useFilters(): [Filters, (changed: Partial<Filters>) => void] {
  const search = useSyncExternalStore(
    (changed) => {
      window.addEventListener(addressChanged, changed);
      return () => window.removeEventListener(addressChanged, changed);
    },
    () => window.location.search,
  );
  const change = useCallback((changed: Partial<Filters>) => {
    const next = writeFilters({ ...readFilters(window.location.search), ...changed });
    window.history.pushState(null, '', window.location.pathname + next);
    window.dispatchEvent(new PopStateEvent(addressChanged));
  }, []);
  return [readFilters(search), change];
}
