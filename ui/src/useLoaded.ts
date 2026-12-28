import { useEffect, useState } from 'react';

/**
 * What was loaded. `last` is what was loaded before a later loading failed, and `outdated` says that the last update
 * failed, so that the data may be old.
 */
export type Loaded<Data> =
  | { status: 'loading' }
  | { status: 'failed'; reason: string; last?: Data }
  | { status: 'loaded'; data: Data; outdated?: true };

export type Answer<Data> = { data?: Data; error?: { error: string }; response?: Response };

const unreachable = 'Omnigrex did not answer. It may be stopped, or your sign-in may have ended.';

/** The data that the API answers, or the reason why it has none. */
export async function dataOf<Data>(answer: Promise<Answer<Data>>): Promise<{ data: Data } | { reason: string }> {
  try {
    const { data, error } = await answer;
    return data === undefined ? { reason: error?.error ?? unreachable } : { data };
  } catch {
    // There is no answer, or one that is not of the API, such as the page of a proxy.
    return { reason: unreachable };
  }
}

/**
 * Loads what `load` reads from the API, again whenever `key`, which names it, changes. It also loads it again when
 * `version` changes, and leaves what there is until then. When `update` changes, it loads it, too, but nobody asked for
 * that, so when it fails, what there is stays as `outdated`. Without `load` it has nothing.
 */
export function useLoaded<Data>(
  key: string,
  load: ((signal: AbortSignal) => Promise<Answer<Data>>) | undefined,
  version = 0,
  update = 0,
): Loaded<Data> {
  const [result, setResult] = useState<{ key: string; version: number; loaded: Loaded<Data> }>();

  // biome-ignore lint/correctness/useExhaustiveDependencies: key names what load reads, and load is a new function with every render.
  useEffect(() => {
    if (load === undefined) {
      setResult(undefined);
      return;
    }
    const aborter = new AbortController();
    dataOf(load(aborter.signal)).then((answer) => {
      if (aborter.signal.aborted) {
        return;
      }
      setResult((before) => {
        if ('reason' in answer && before?.key === key && before.version === version) {
          return before.loaded.status === 'loaded'
            ? { ...before, loaded: { ...before.loaded, outdated: true } }
            : before;
        }
        const last = before?.key === key ? latest(before.loaded) : undefined;
        return {
          key,
          version,
          loaded: 'data' in answer ? { status: 'loaded', ...answer } : { status: 'failed', ...answer, last },
        };
      });
    });
    return () => aborter.abort();
  }, [key, version, update]);

  return result?.key === key ? result.loaded : { status: 'loading' };
}

/** What was loaded last, also when a later loading failed. */
export function latest<Data>(loaded: Loaded<Data>): Data | undefined {
  switch (loaded.status) {
    case 'loaded':
      return loaded.data;
    case 'failed':
      return loaded.last;
    default:
      return undefined;
  }
}
