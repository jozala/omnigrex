import { useEffect, useRef, useState } from 'react';
import { type ActionResult, api, type CreationResult, type NewWorkItem as Wanted } from '../api/client';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import { LoadingFailed, Notice } from '../Notice';
import { notBlank } from '../notBlank';
import { useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { useWrites } from '../writes';
import './starting.css';

const empty = { repository: '', title: '', description: '', workflow: '', mirror: false };

/**
 * The form that creates a Work Item, starts a Workflow on it, and has it mirrored, as the person wants (UI-Q15, Q28).
 * Nothing in it can be changed while it is on its way, since the page of the Work Item follows it.
 */
export function NewWorkItem() {
  useTitle('New Work Item');
  const offered = useLoaded('repositories', (signal) => api.GET('/api/repositories', { signal }));
  const { sending, decision, submit } = useWrites();
  const [work, setWork] = useState(empty);
  const [created, setCreated] = useState<CreationResult>();
  const change = (changed: Partial<typeof empty>) => setWork((before) => ({ ...before, ...changed }));

  async function create() {
    const { repository, title, description, workflow, mirror } = work;
    const body: Wanted = { repository, title, description, ...(workflow && { workflow }), ...(mirror && { mirror }) };
    let result: CreationResult | undefined;
    await submit(body, async (key) => {
      const answer = await api.POST('/api/work-items', { params: { header: { 'Idempotency-Key': key } }, body });
      result = answer.data;
      return answer;
    });
    if (!result?.accepted) {
      return;
    }
    setCreated(result);
    if (result.start?.accepted !== false && result.mirror?.accepted !== false) {
      window.location.assign(`/work-items/${result.reference}`);
    }
  }

  return (
    <>
      <nav>
        <a href="/">All Work Items</a>
      </nav>
      <h1>New Work Item</h1>
      {offered.status === 'loading' && <p role="status">Loading the repositories…</p>}
      {offered.status === 'failed' && (
        <LoadingFailed title="The repositories could not be loaded" reason={offered.reason} />
      )}
      {offered.status === 'loaded' &&
        !created &&
        offered.data.repositories.length === 0 &&
        (offered.data.unknown ? (
          <LoadingFailed
            title="The repositories are not known yet"
            reason="Omnigrex could not read from the code host yet where it is installed. It keeps trying."
          />
        ) : (
          <Notice
            title="There is no repository to work in"
            text="Omnigrex is not installed on any repository yet. Whoever runs it can install its app on the code host."
          />
        ))}
      {offered.status === 'loaded' && !created && offered.data.repositories.length > 0 && (
        <form
          className="starting"
          onSubmit={(event) => {
            event.preventDefault();
            create();
          }}
        >
          <label>
            Repository
            <select
              required
              disabled={sending}
              value={work.repository}
              onChange={(event) => change({ repository: event.target.value, workflow: '' })}
            >
              <option value="">Choose a repository</option>
              {offered.data.repositories.map(({ name }) => (
                <option key={name}>{name}</option>
              ))}
            </select>
          </label>
          <label>
            Title
            <input
              type="text"
              required
              readOnly={sending}
              value={work.title}
              onChange={(event) => {
                notBlank(event);
                change({ title: event.target.value });
              }}
            />
          </label>
          <label>
            Description
            <textarea
              rows={10}
              readOnly={sending}
              value={work.description}
              onChange={(event) => change({ description: event.target.value })}
            />
          </label>
          <WorkflowToStart
            repository={work.repository}
            workflow={work.workflow}
            disabled={sending}
            onChange={(workflow) => change({ workflow })}
          />
          {offered.data.mirror_kind && (
            <label className="check">
              <input
                type="checkbox"
                disabled={sending}
                checked={work.mirror}
                onChange={(event) => change({ mirror: event.target.checked })}
              />
              Create a new {offered.data.mirror_kind} for it
            </label>
          )}
          <button type="submit" disabled={sending}>
            Create Work Item
          </button>
          <Decided sending={sending} decision={decision} />
          {decision?.status === 'failed' && (
            <p>
              The Work Item may have been created all the same. Sending the same again creates no second one. Before you
              send something else, look for it in the{' '}
              <a href={overview(work)} target="_blank" rel="noopener">
                overview
              </a>
              .
            </p>
          )}
        </form>
      )}
      {created && <Created result={created} mirrorKind={offered.status === 'loaded' ? offered.data.mirror_kind : ''} />}
    </>
  );
}

/** Where the overview lists the Work Item if there is one: among the active ones once its Workflow was started. */
function overview({ workflow }: { workflow: string }): string {
  return workflow ? '/' : '/?state=not_started';
}

/** Offers the Workflows of the repository, once the person chose one. The Work Item can also be created without any. */
function WorkflowToStart(props: {
  repository: string;
  workflow: string;
  disabled: boolean;
  onChange: (workflow: string) => void;
}) {
  const { repository, workflow, disabled, onChange } = props;
  const [version, setVersion] = useState(0);
  const offered = useLoaded(
    repository,
    async (signal) =>
      repository
        ? api.GET('/api/workflows', { params: { query: { repository } }, signal })
        : { data: { workflows: [] } },
    version,
  );
  return (
    <>
      <label>
        Workflow
        <select disabled={disabled} value={workflow} onChange={(event) => onChange(event.target.value)}>
          <option value="">Start none now</option>
          {offered.status === 'loaded' && offered.data.workflows.map(({ name }) => <option key={name}>{name}</option>)}
        </select>
      </label>
      {offered.status === 'loaded' && <Unreadable reason={offered.data.unreadable} />}
      {offered.status === 'failed' && (
        <LoadingFailed
          title="The Workflows could not be loaded"
          reason={offered.reason}
          again={() => setVersion((before) => before + 1)}
        />
      )}
    </>
  );
}

/** Says why the default branch has no Workflow that can run, if that is so. */
export function Unreadable({ reason }: { reason?: string }) {
  return reason ? (
    <div className="outcome alert">
      <p>Omnigrex cannot run the Workflows of the default branch, so none can be started:</p>
      <p className="reason">
        <Words text={reason} />
      </p>
    </div>
  ) : null;
}

/** Says what became of the creation. The page of the Work Item is on its way when everything happened. */
function Created({ result, mirrorKind }: { result: CreationResult; mirrorKind?: string }) {
  const missing: [string, ActionResult | undefined][] = [
    ['The Workflow was not started', result.start],
    [`The ${mirrorKind} was not created`, result.mirror],
  ];
  const said = useRef<HTMLParagraphElement>(null);
  // The form is gone, and with it the button that had the focus.
  useEffect(() => said.current?.focus(), []);
  return (
    <>
      <p ref={said} role="status" tabIndex={-1}>
        <a href={`/work-items/${result.reference}`}>{result.reference}</a> was created.
      </p>
      {missing.map(
        ([title, became]) =>
          became?.accepted === false && (
            <Notice key={title} role="alert" title={title}>
              <p className="reason">
                <Words text={became.reason ?? ''} />
              </p>
              <p>You can do it on the page of the Work Item.</p>
            </Notice>
          ),
      )}
    </>
  );
}
