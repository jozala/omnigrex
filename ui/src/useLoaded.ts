import { useEffect, useState } from 'react';

export type Loaded<Data> =
  { status: 'loading' } | { status: 'failed'; reason: string } | { status: 'loaded'; data: Data };

type Answer<Data> = { data?: Data; error?: { error: string } };

const unreachable = 'Omnigrex did not answer. It may be stopped, or your sign-in may have ended.';

/** Loads what `load` reads from the API, again whenever `key`, which names it, changes. */
export function useLoaded<Data>(key: string, load: (signal: AbortSignal) => Promise<Answer<Data>>): Loaded<Data> {
  const [result, setResult] = useState<{ key: string; loaded: Loaded<Data> }>();

  // biome-ignore lint/correctness/useExhaustiveDependencies: key names what load reads, and load is a new function with every render.
  useEffect(() => {
    const aborter = new AbortController();
    const settle = (loaded: Loaded<Data>) => {
      if (!aborter.signal.aborted) {
        setResult({ key, loaded });
      }
    };
    load(aborter.signal).then(
      ({ data, error }) =>
        settle(
          data === undefined ? { status: 'failed', reason: error?.error ?? unreachable } : { status: 'loaded', data },
        ),
      // There is no answer, or one that is not of the API, such as the page of a proxy.
      () => settle({ status: 'failed', reason: unreachable }),
    );
    return () => aborter.abort();
  }, [key]);

  return result?.key === key ? result.loaded : { status: 'loading' };
}
