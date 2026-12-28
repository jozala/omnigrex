import { useState } from 'react';
import { type Action, type ActionList, api, type WorkItemPage } from '../api/client';
import { type Loaded, latest } from '../useLoaded';
import { useWrites } from '../writes';
import { handoffOf } from './needs';

/** Where on the page a person did something, and learns what became of it: in its main part, or in the side column. */
export type Place = 'main' | 'column';

/** What a person wrote for an action, which stays until it was sent or they clear it, also when the action goes. */
type Draft = { action: Action; text: string; open: boolean };

/** What an action does and why it cannot be done, which another state of the Work Item changes. */
const unknown = { stage: undefined, merged: undefined, reason: undefined, warning: undefined, note: undefined };

export type Acting = ReturnType<typeof useActing>;

export const idOf = ({ kind, name }: Action) => `${kind} ${name ?? ''}`;

/**
 * The actions on a Work Item, with what a person wrote for them. An action can go from the panel to the side column or
 * back whenever the page updates, so both get it from here.
 *
 * While `actions` is `old`, from before the Work Item changed, each action keeps its place, but none can be done, and nobody
 * sees what was so of it then: that is invisible until it is read again, and gone when that fails.
 */
export function useActing(
  page: WorkItemPage | undefined,
  actions: Loaded<ActionList>,
  old: boolean,
  readAgain: () => void,
) {
  const { sending, decision, write } = useWrites();
  const [place, setPlace] = useState<Place>('main');
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  const listed = latest(actions)?.actions ?? [];
  const offered = old && actions.status === 'failed' ? listed.map((action) => ({ ...action, ...unknown })) : listed;
  const draftOf = (action: Action): Draft => drafts[idOf(action)] ?? { action, text: '', open: false };
  const change = (action: Action, changed: Partial<Draft>) =>
    setDrafts((before) => ({
      ...before,
      [idOf(action)]: { text: '', open: false, ...before[idOf(action)], ...changed, action },
    }));
  // Only after a Human Handoff does the next Turn get the note of a resume, whatever its Stage reads.
  const takesText = ({ kind, input }: Action) =>
    kind === 'resume' ? !!page && !!handoffOf(page) : input === 'optional' || input === 'required';

  async function run(action: Action, from: Place) {
    // What came of the one that is on its way is told where the person did that.
    if (!page || old || sending) {
      return;
    }
    const id = idOf(action);
    const text = takesText(action) ? draftOf(action).text : '';
    setPlace(from);
    const decided = await write(id, action.key, (key) => send(page.work_item.reference, action, text, key), text);
    if (decided?.status === 'accepted') {
      // What was written since the click was not sent.
      setDrafts((before) =>
        before[id]?.text === text ? { ...before, [id]: { action, text: '', open: false } } : before,
      );
    }
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }

  return {
    sending,
    decision,
    place,
    old,
    /** Whether they are read again, and nothing went wrong with it. */
    reading: old && actions.status !== 'failed',
    offered,
    /** The actions that are not offered any more, but for which a person wrote something. */
    gone: Object.values(drafts)
      .filter(({ action, text }) => text !== '' && !offered.some((other) => idOf(other) === idOf(action)))
      .map(({ action }) => ({
        ...action,
        admissible: false,
        merged: false,
        reason: 'this action is not offered now.',
      })),
    draftOf,
    takesText,
    open: (action: Action) => change(action, { open: true }),
    write: (action: Action, text: string) => change(action, { text, open: true }),
    run,
  };
}

function send(reference: string, action: Action, text: string, key: string) {
  const path = { reference };
  const header = { 'Idempotency-Key': key };
  switch (action.kind) {
    case 'declared':
      return api.POST('/api/work-items/{reference}/actions/{action}', {
        params: { path: { ...path, action: action.name ?? '' }, header },
        body: text ? { text } : {},
      });
    case 'resume':
      return api.POST('/api/work-items/{reference}/resume', {
        params: { path, header },
        body: text ? { note: text } : {},
      });
    case 'close':
      return api.POST('/api/work-items/{reference}/close', { params: { path, header } });
    case 'reopen':
      return api.POST('/api/work-items/{reference}/reopen', { params: { path, header } });
  }
}
