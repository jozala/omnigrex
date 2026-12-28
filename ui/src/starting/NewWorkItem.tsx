import { useEffect, useRef, useState } from 'react';
import { type ActionResult, api, type CreationResult, type NewWorkItem as Wanted } from '../api/client';
import { Checkbox } from '../components/Checkbox';
import { textLink } from '../components/links';
import { Page } from '../components/Page';
import { SelectField } from '../components/SelectField';
import { Button } from '../components/ui/button';
import { Decided } from '../Decided';
import { LoadingFailed, Notice } from '../Notice';
import { useLoaded } from '../useLoaded';
import { useTitle } from '../useTitle';
import { useWrites } from '../writes';
import { TextFields } from './TextFields';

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
  const { repository } = work;
  const [version, setVersion] = useState(0);
  // They are those of the repository, once the person chose one.
  const workflows = useLoaded(
    repository,
    async (signal) =>
      repository
        ? api.GET('/api/workflows', { params: { query: { repository } }, signal })
        : { data: { workflows: [] } },
    version,
  );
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
    <Page title="New Work Item" name="New Work Item">
      {/* As wide as a text can be read. */}
      <div className="@container grid max-w-2xl min-w-0 gap-4">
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
            className="grid min-w-0 gap-5"
            onSubmit={(event) => {
              event.preventDefault();
              create();
            }}
          >
            <TextFields texts={work} readOnly={sending} onChange={change} />
            <div className="grid min-w-0 gap-x-4 gap-y-3 @md:grid-cols-2 @xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] @xl:items-end">
              <SelectField
                label="Repository"
                required
                disabled={sending}
                value={repository}
                onChange={(event) => change({ repository: event.target.value, workflow: '' })}
              >
                <option value="">Choose a repository</option>
                {offered.data.repositories.map(({ name }) => (
                  <option key={name}>{name}</option>
                ))}
              </SelectField>
              {/* The Work Item can also be created without any. */}
              <SelectField
                label="Workflow"
                disabled={sending}
                value={work.workflow}
                onChange={(event) => change({ workflow: event.target.value })}
              >
                <option value="">Start none now</option>
                {workflows.status === 'loaded' &&
                  workflows.data.workflows.map(({ name }) => <option key={name}>{name}</option>)}
              </SelectField>
              {offered.data.mirror_kind && (
                <Checkbox
                  disabled={sending}
                  checked={work.mirror}
                  onChange={(event) => change({ mirror: event.target.checked })}
                >
                  Create a new {offered.data.mirror_kind} for it
                </Checkbox>
              )}
            </div>
            {workflows.status === 'loaded' && <Unreadable reason={workflows.data.unreadable} />}
            {workflows.status === 'failed' && (
              <LoadingFailed
                title="The Workflows could not be loaded"
                reason={workflows.reason}
                again={() => setVersion((before) => before + 1)}
              />
            )}
            <Button type="submit" variant="primary" className="justify-self-start">
              Create Work Item
            </Button>
            <Decided sending={sending} decision={decision} />
            {decision?.status === 'failed' && (
              <p>
                The Work Item may have been created all the same. Sending the same again creates no second one. Before
                you send something else, look for it on Home, among the Work Items that are{' '}
                <a href="/?state=not_started" target="_blank" rel="noopener" className={textLink}>
                  not started
                </a>{' '}
                and the{' '}
                <a href="/" target="_blank" rel="noopener" className={textLink}>
                  active ones
                </a>
                .
              </p>
            )}
          </form>
        )}
        {created && (
          <Created result={created} mirrorKind={offered.status === 'loaded' ? offered.data.mirror_kind : ''} />
        )}
      </div>
    </Page>
  );
}

/** Says why the default branch has no Workflow that can run, if that is so. */
export function Unreadable({ reason }: { reason?: string }) {
  return (
    reason && (
      <Notice title="Omnigrex cannot run the Workflows of the default branch, so none can be started" reason={reason} />
    )
  );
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
        <a href={`/work-items/${result.reference}`} className={textLink}>
          {result.reference}
        </a>{' '}
        was created.
      </p>
      {missing.map(
        ([title, became]) =>
          became?.accepted === false && (
            <Notice key={title} role="alert" title={title} reason={became.reason}>
              <p>You can do it on the page of the Work Item.</p>
            </Notice>
          ),
      )}
    </>
  );
}
