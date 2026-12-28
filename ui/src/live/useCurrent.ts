import { useEffect, useReducer, useRef, useState, useSyncExternalStore } from 'react';
import type { RunningTurn } from '../api/client';
import { type Answer, type Loaded, useLoaded } from '../useLoaded';
import { Pacer } from './pacer';
import { stream } from './stream';

type Options = {
  /** The reference of the Work Item whose changes it shows, or nothing for all. */
  of?: string;
  /** How many milliseconds go by at least between two reads that nobody asked for. */
  pause: number;
  version?: number;
  /**
   * Whether it stands beside what the page is about. Then nobody is told when a read fails: it tries again by itself, and
   * the event stream goes on for the rest of the page.
   */
  aside?: boolean;
};

/**
 * useLoaded for what follows the event stream (UI-Q36): it loads the data again soon after something changed. When that
 * fails, what there is stays, and it tries again with the stream. Without `load` it reads nothing.
 */
export function useCurrent<Data>(
  key: string,
  load: ((signal: AbortSignal) => Promise<Answer<Data>>) | undefined,
  { of, pause, version, aside = false }: Options,
): Loaded<Data> {
  const [update, readAgain] = useReducer((before: number) => before + 1, 0);
  // A tab that nobody sees reads when it is shown again.
  const [pacer] = useState(() => new Pacer(() => document.visibilityState !== 'hidden' && readAgain(), pause));
  useEffect(() => {
    const leave = stream.listen({
      changed: (reference) => {
        if (of === undefined || of === reference) {
          pacer.changed();
        }
      },
      missed: () => pacer.missed(),
    });
    return () => {
      leave();
      pacer.stop();
      stream.read(pacer, true);
    };
  }, [pacer, of]);

  // It can change while a read is on its way, and what counts is what the page is about when that ends.
  const missable = aside || load === undefined;
  const asideNow = useRef(missable);
  useEffect(() => {
    asideNow.current = missable;
    if (missable) {
      // The page does not miss what it does not show, also when the last read of it failed.
      stream.read(pacer, true);
    }
  }, [missable, pacer]);

  const loadPaced =
    load &&
    (async (signal: AbortSignal) => {
      // What is not there is an answer, too.
      let answered = false;
      pacer.started();
      try {
        const answer = await load(signal);
        answered = answer.data !== undefined || answer.response?.status === 404;
        return answer;
      } finally {
        if (!signal.aborted) {
          if (asideNow.current && !answered) {
            pacer.failed();
          } else {
            pacer.settled();
          }
          if (!asideNow.current) {
            stream.read(pacer, answered);
          }
        }
      }
    });
  return useLoaded(key, loadPaced, version, update);
}

/** What the agents do now, for each Work Item by its reference. */
export function useRunningTurns(): (reference: string) => RunningTurn[] {
  const { turns } = useSyncExternalStore(stream.watch, stream.now);
  return (reference) => turns.filter(({ work_item }) => work_item === reference);
}

/** Whether the page misses what changes for a while already. */
export function useBehind(): boolean {
  return useSyncExternalStore(stream.watch, () => stream.now().behind);
}
