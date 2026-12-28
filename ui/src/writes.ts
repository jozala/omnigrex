import { useRef, useState } from 'react';
import type { ActionResult } from './api/client';
import { type Answer, dataOf } from './useLoaded';

/**
 * What became of a write: Omnigrex accepted it, or it was done before and this one changed nothing, by somebody else or
 * by the person (`you`) with something else than what is on the page now, or Omnigrex refused it, or nobody knows,
 * since the request failed. What the person wrote was only taken when it was accepted. The agent that it is for reads it
 * `later`, when it does not run now, and what it starts waits until the Stage `waitsFor` has ended, if that is one. It
 * does not start when the work ends or stops first, and, if it can be `dropped`, when the Change Proposal has a new
 * commit by then.
 */
export type Decision =
  | { status: 'accepted'; by?: string; later: boolean; waitsFor?: string; dropped?: boolean }
  | { status: 'done_before'; by: string; you: boolean }
  | { status: 'refused'; reason: string }
  | { status: 'failed'; reason: string };

type Send = (key: string) => Promise<Answer<ActionResult>>;

/**
 * Sends the writes of one form, one at a time, so that a double click sends one. `write` sends one with a key that
 * the API gave, and `submit` one with a key of its own.
 *
 * Until Omnigrex answered a write, nobody knows whether it was done, so its repetition has the same key, whatever the
 * page has read since: with the key of what the page shows now, it would be done a second time (UI-Q12).
 */
export function useWrites() {
  const [sending, setSending] = useState(false);
  const [decision, setDecision] = useState<Decision>();
  const busy = useRef(false);
  // The latest submission of each thing that was not accepted yet.
  const submitted = useRef(new Map<string, { content: string; key: string }>());
  // The writes without an answer by what they do, with what was sent, so that a later answer may be about it.
  const unanswered = useRef(new Map<string, { key: string; contents: string[] }>());

  /**
   * Returns what became of the write of content, or nothing when another one is on its way. `what` names what the write
   * does, which stays the same when the API gives another key for it.
   */
  async function write(what: string, key: string, send: Send, content?: unknown): Promise<Decision | undefined> {
    if (busy.current) {
      return undefined;
    }
    busy.current = true;
    setSending(true);
    setDecision(undefined);
    const text = JSON.stringify(content) ?? '';
    const { key: used, contents } = unanswered.current.get(what) ?? { key, contents: [] };
    // Once the page has another key, the person may mean to do it a second time, so they learn that it was done before.
    const same = used === key && contents.length > 0 && contents.every((sent) => sent === text);
    const decided = decisionOf(await dataOf(send(used)), same);
    if (decided.status === 'failed') {
      unanswered.current.set(what, { key: used, contents: [...contents, text] });
    } else {
      unanswered.current.delete(what);
    }
    busy.current = false;
    setSending(false);
    setDecision(decided);
    return decided;
  }

  /**
   * Sends content. The same content keeps its key until it is accepted, so it acts once also when the answer to an
   * earlier try was lost. Other content is another submission. `what` tells apart what the forms of several things submit.
   */
  async function submit(content: unknown, send: Send, what = ''): Promise<Decision | undefined> {
    if (busy.current) {
      return undefined;
    }
    const text = JSON.stringify(content);
    let submission = submitted.current.get(what);
    if (submission?.content !== text) {
      submission = { content: text, key: newKey() };
      submitted.current.set(what, submission);
    }
    const { key } = submission;
    const decided = await write(key, key, send, content);
    if (decided?.status === 'accepted') {
      submitted.current.delete(what);
    }
    return decided;
  }

  return { sending, decision, write, submit };
}

/** What answer tells. `sentBefore` is whether it can only be about the same, which was sent before without an answer. */
function decisionOf(answer: { data: ActionResult } | { reason: string }, sentBefore: boolean): Decision {
  if ('reason' in answer) {
    return { status: 'failed', reason: answer.reason };
  }
  const {
    accepted,
    by,
    repeated,
    reason = 'Omnigrex refused this.',
    delivered_later: later = false,
    waits_for: waitsFor,
    dropped_on_new_commit: dropped,
  } = answer.data;
  if (!accepted) {
    return { status: 'refused', reason };
  }
  if (repeated === undefined || (repeated === 'by_you' && sentBefore)) {
    return { status: 'accepted', by: by?.name, later, waitsFor, dropped };
  }
  return { status: 'done_before', by: by?.name ?? 'Somebody', you: repeated === 'by_you' };
}

/** A new Idempotency-Key. crypto.randomUUID is missing where Omnigrex is served without TLS. */
function newKey(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, '0')).join('');
}
