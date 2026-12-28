import { useState } from 'react';
import { api, type WorkflowStartList } from '../api/client';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { type Loaded, latest } from '../useLoaded';
import { useWrites } from '../writes';
import { Unreadable } from './NewWorkItem';

type Props = {
  reference: string;
  starts: Loaded<WorkflowStartList>;
  /** Reads the page again. */
  readAgain: () => void;
};

/** Starts a Workflow on the Work Item (UI-Q28), or says why that is not possible now (UI-Q12). */
export function StartWorkflow({ reference, starts, readAgain }: Props) {
  const { sending, decision, write } = useWrites();
  const [chosen, setChosen] = useState('');
  if (starts.status === 'loading') {
    return (
      <section aria-labelledby="start" className="grid min-w-0 gap-3">
        <h2 id="start" className="text-base font-semibold">
          Start a Workflow
        </h2>
        <p role="status">Loading the Workflows…</p>
      </section>
    );
  }
  const list = latest(starts);

  async function start(workflow: string, key: string) {
    const body = { workflow };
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
      setChosen((now) => (now === workflow ? '' : now));
    }
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }

  return (
    <section aria-labelledby="start" className="grid min-w-0 gap-3">
      <h2 id="start" className="text-base font-semibold">
        Start a Workflow
      </h2>
      {starts.status === 'failed' && (
        <LoadingFailed title="The Workflows could not be loaded" reason={starts.reason} again={readAgain} />
      )}
      {list && <Starts list={list} chosen={chosen} onChoose={setChosen} onStart={start} />}
      <Decided sending={sending} decision={decision} />
    </section>
  );
}

function Starts(props: {
  list: WorkflowStartList;
  chosen: string;
  onChoose: (workflow: string) => void;
  onStart: (workflow: string, key: string) => void;
}) {
  const { workflows, unreadable } = props.list;
  if (unreadable) {
    return <Unreadable reason={unreadable} />;
  }
  if (workflows.length === 0) {
    return <p className="meaning">The repository has no Workflow that a person may start.</p>;
  }
  const start = workflows.find(({ name }) => name === props.chosen);
  // Without a choice, the page says why there is nothing to choose.
  const hindered = start ? [start] : workflows.some(({ admissible }) => admissible) ? [] : workflows;
  const reasons = new Set(hindered.map(({ reason }) => reason));
  return (
    <form
      className="writing row"
      onSubmit={(event) => {
        event.preventDefault();
        if (start?.admissible) {
          props.onStart(start.name, start.key);
        }
      }}
    >
      <label>
        Workflow
        <select value={start?.name ?? ''} onChange={(event) => props.onChoose(event.target.value)}>
          <option value="">Choose a Workflow</option>
          {workflows.map(({ name }) => (
            <option key={name}>{name}</option>
          ))}
        </select>
      </label>
      <button type="submit" disabled={!start?.admissible}>
        Start
      </button>
      {[...reasons].map(
        (reason) =>
          reason && (
            <p key={reason} className="reason meaning">
              <Words text={reason} />
            </p>
          ),
      )}
    </form>
  );
}
