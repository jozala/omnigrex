import { useRef, useState } from 'react';
import { type ActionResult, api } from './api/client';
import { type Answer, dataOf, useLoaded } from './useLoaded';

/**
 * What became of a write: Omnigrex accepted it, somebody else, whom `by` names, did the same before, Omnigrex
 * refused it, or nobody knows, since the request failed.
 */
export type Decision =
  | { status: 'accepted' }
  | { status: 'done_before'; by: string }
  | { status: 'refused'; reason: string }
  | { status: 'failed'; reason: string };

type Send = (key: string) => Promise<Answer<ActionResult>>;

/**
 * Sends the writes of one form, one at a time, so that a double click sends one. `write` sends one with a key that
 * the API gave, and `submit` one with a key of its own.
 */
export function useWrites() {
  const [sending, setSending] = useState(false);
  const [decision, setDecision] = useState<Decision>();
  const busy = useRef(false);
  const me = useLoaded('me', (signal) => api.GET('/api/me', { signal }));
  const submitted = useRef<{ content: string; key: string }>(undefined);

  /** Returns what became of the write, or nothing when another one is on its way. */
  async function write(key: string, send: Send): Promise<Decision | undefined> {
    if (busy.current) {
      return undefined;
    }
    busy.current = true;
    setSending(true);
    setDecision(undefined);
    const decided = await decisionOf(send(key), me.status === 'loaded' ? me.data.name : undefined);
    busy.current = false;
    setSending(false);
    setDecision(decided);
    return decided;
  }

  /**
   * Sends content. The same content keeps its key until it is accepted, so it acts once also when the answer to an
   * earlier try was lost. Other content is another submission.
   */
  async function submit(content: unknown, send: Send): Promise<Decision | undefined> {
    if (busy.current) {
      return undefined;
    }
    const text = JSON.stringify(content);
    if (submitted.current?.content !== text) {
      submitted.current = { content: text, key: newKey() };
    }
    const decided = await write(submitted.current.key, send);
    if (decided?.status === 'accepted') {
      submitted.current = undefined;
    }
    return decided;
  }

  return { sending, decision, write, submit };
}

async function decisionOf(answer: Promise<Answer<ActionResult>>, me: string | undefined): Promise<Decision> {
  const result = await dataOf(answer);
  if ('reason' in result) {
    return { status: 'failed', reason: result.reason };
  }
  const { accepted, by, reason = 'Omnigrex refused this.' } = result.data;
  if (!accepted) {
    return { status: 'refused', reason };
  }
  return by && me !== undefined && by.name !== me ? { status: 'done_before', by: by.name } : { status: 'accepted' };
}

/** A new Idempotency-Key. crypto.randomUUID is missing where Omnigrex is served without TLS. */
function newKey(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
}
