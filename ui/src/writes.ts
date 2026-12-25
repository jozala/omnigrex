import { useRef, useState } from 'react';
import type { ActionResult } from './api/client';
import { type Answer, dataOf } from './useLoaded';

/**
 * What became of a write: Omnigrex accepted it, or it was done before and this one changed nothing, by somebody else or
 * by the person (`you`) with something else than what is on the page now, or Omnigrex refused it, or nobody knows,
 * since the request failed. What the person wrote was only taken when it was accepted. The agent that it is for reads it
 * `later`, when it does not run now.
 */
export type Decision =
  | { status: 'accepted'; by?: string; later: boolean }
  | { status: 'done_before'; by: string; you: boolean }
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
  const submitted = useRef<{ content: string; key: string }>(undefined);
  // What was sent with a key while no answer came, so that a later answer may be about it.
  const unanswered = useRef<{ key: string; contents: string[] }>(undefined);

  /** Returns what became of the write of content, or nothing when another one is on its way. */
  async function write(key: string, send: Send, content?: unknown): Promise<Decision | undefined> {
    if (busy.current) {
      return undefined;
    }
    busy.current = true;
    setSending(true);
    setDecision(undefined);
    const text = JSON.stringify(content) ?? '';
    const contents = unanswered.current?.key === key ? unanswered.current.contents : [];
    const decided = decisionOf(await dataOf(send(key)), contents.length > 0 && contents.every((sent) => sent === text));
    unanswered.current = decided.status === 'failed' ? { key, contents: [...contents, text] } : undefined;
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
    const decided = await write(submitted.current.key, send, content);
    if (decided?.status === 'accepted') {
      submitted.current = undefined;
    }
    return decided;
  }

  return { sending, decision, write, submit };
}

/** What answer tells. `sentBefore` is whether the same was sent with the key before and no answer came. */
function decisionOf(answer: { data: ActionResult } | { reason: string }, sentBefore: boolean): Decision {
  if ('reason' in answer) {
    return { status: 'failed', reason: answer.reason };
  }
  const { accepted, by, repeated, reason = 'Omnigrex refused this.', delivered_later: later = false } = answer.data;
  if (!accepted) {
    return { status: 'refused', reason };
  }
  if (repeated === undefined || (repeated === 'by_you' && sentBefore)) {
    return { status: 'accepted', by: by?.name, later };
  }
  return { status: 'done_before', by: by?.name ?? 'Somebody', you: repeated === 'by_you' };
}

/** A new Idempotency-Key. crypto.randomUUID is missing where Omnigrex is served without TLS. */
function newKey(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
}
