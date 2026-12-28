import { useId, useState } from 'react';
import { api, type WorkflowStartList, type WorkItem } from '../api/client';
import { labelLook } from '../components/TextField';
import { Button } from '../components/ui/button';
import { NativeSelect } from '../components/ui/native-select';
import { LoadingFailed } from '../Notice';
import { type Loaded, latest } from '../useLoaded';
import { Reason } from '../workItem/Reason';
import type { Place } from '../workItem/useActing';
import { useWrites } from '../writes';
import { Unreadable } from './NewWorkItem';

export type Starting = ReturnType<typeof useStart>;

/** The start of a Workflow on a Work Item, whose form goes to the side column once one was started. */
export function useStart(reference: string, readAgain: () => void) {
  const { sending, decision, write } = useWrites();
  const [chosen, choose] = useState('');
  const [place, setPlace] = useState<Place>('main');

  async function start(workflow: string, key: string, from: Place) {
    const body = { workflow };
    setPlace(from);
    const decided = await write(
      workflow,
      key,
      (key) =>
        api.POST('/api/work-items/{reference}/start', {
          params: { path: { reference }, header: { 'Idempotency-Key': key } },
          body,
        }),
      body,
    );
    if (decided?.status === 'accepted') {
      // Another choice from meanwhile stays.
      choose((now) => (now === workflow ? '' : now));
    }
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }

  return { sending, decision, place, chosen, choose, start };
}

/** The states in which a Workflow can start after the first one. */
const ended: WorkItem['state'][] = ['completed', 'human_handoff', 'cancelled', 'dormant'];

type Props = {
  workItem: WorkItem;
  starts: Loaded<WorkflowStartList>;
  /** Whether starts is from before the Work Item changed. */
  old: boolean;
  starting: Starting;
  place: Place;
  /** Reads the page again. */
  readAgain: () => void;
};

/**
 * Starts a Workflow on the Work Item (UI-Q28). Before the first one, it is what a person comes for, so it also says why that
 * is not possible now (UI-Q12). Later it stands in the side column, and only while one can start (RD-14), or could if the
 * Workflows were read.
 */
export function StartWorkflow({ workItem, starts, old, starting, place, readAgain }: Props) {
  const list = latest(starts);
  const possible = list?.workflows.some(({ admissible }) => admissible);
  const known = starts.status !== 'failed' && !list?.unreadable;
  if (place === 'column' && (workItem.merged || !ended.includes(workItem.state) || (known && !possible))) {
    return null;
  }
  return (
    <section aria-labelledby="start" className="grid min-w-0 gap-3">
      <h2 id="start" className="text-base font-semibold">
        Start a Workflow
      </h2>
      {starts.status === 'loading' && <p role="status">Loading the Workflows…</p>}
      {starts.status === 'failed' && (
        <LoadingFailed title="The Workflows could not be loaded" reason={starts.reason} again={readAgain} />
      )}
      {list?.unreadable && <Unreadable reason={list.unreadable} />}
      {list && !list.unreadable && (place === 'main' || possible) && (
        <Starts list={list} old={old} lost={old && starts.status === 'failed'} starting={starting} place={place} />
      )}
    </section>
  );
}

function Starts({
  list: { workflows },
  old,
  lost,
  starting,
  place,
}: Pick<Props, 'old' | 'starting' | 'place'> & {
  list: WorkflowStartList;
  /** Whether it is old and could not be read again. */
  lost: boolean;
}) {
  const id = useId();
  if (workflows.length === 0) {
    return <p className="text-muted-foreground">The repository has no Workflow that a person may start.</p>;
  }
  const start = workflows.find(({ name }) => name === starting.chosen);
  // Without a choice, the page says why there is nothing to choose.
  const hindered = start ? [start] : workflows.some(({ admissible }) => admissible) ? [] : workflows;
  const reasons = new Set(hindered.map(({ reason }) => reason));
  return (
    <form
      data-reading={old || undefined}
      className="grid max-w-md min-w-0 grid-cols-[minmax(0,1fr)_auto] items-end gap-x-2 gap-y-2.5"
      onSubmit={(event) => {
        event.preventDefault();
        if (start?.admissible && !old) {
          starting.start(start.name, start.key, place);
        }
      }}
    >
      <div className={labelLook}>
        <label htmlFor={id}>Workflow</label>
        <NativeSelect
          id={id}
          className="w-full"
          value={start?.name ?? ''}
          onChange={(event) => starting.choose(event.target.value)}
        >
          <option value="">Choose a Workflow</option>
          {workflows.map(({ name }) => (
            <option key={name}>{name}</option>
          ))}
        </NativeSelect>
      </div>
      <Button type="submit" disabled={!start?.admissible || old} focusableWhenDisabled={old}>
        Start
      </Button>
      {!lost && [...reasons].map((reason) => reason && <Reason key={reason} text={reason} className="col-span-full" />)}
    </form>
  );
}
