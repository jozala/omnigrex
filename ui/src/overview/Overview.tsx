import { type ReactNode, useCallback, useSyncExternalStore } from 'react';
import { api, type WorkItem } from '../api/client';
import { useLoaded } from '../useLoaded';
import { choices, type Filters, narrow, readFilters, type StateFilter, states, writeFilters } from './filters';
import { WorkItemTable } from './WorkItemTable';

/** The Work Items of all repositories (UI-Q23). The filters are in the address, so that a person can keep or send it. */
export function Overview() {
  const [filters, setFilters] = useFilters();
  const list = useLoaded(filters.state, (signal) =>
    api.GET('/api/work-items', {
      params: { query: filters.state === 'active' ? {} : { state: filters.state } },
      signal,
    }),
  );
  const workItems = list.status === 'loaded' ? list.data.work_items : [];
  const shown = narrow(workItems, filters);
  return (
    <>
      <h1>Work Items</h1>
      <FilterForm filters={filters} workItems={workItems} onChange={setFilters} />
      <p role="status">
        {list.status === 'loading' && 'Loading the Work Items…'}
        {list.status === 'loaded' && (
          <strong>
            {shown.length || 'No'} {shown.length === 1 ? 'Work Item' : 'Work Items'}
          </strong>
        )}
      </p>
      <p className="meaning">
        {states[filters.state].label}: {states[filters.state].meaning}
      </p>
      {list.status === 'failed' && (
        <Notice role="alert" title="The Work Items could not be loaded" text={list.reason}>
          {/* Loading the whole page again also leads through the sign-in when that is what is missing. */}
          <button type="button" onClick={() => window.location.reload()}>
            Try again
          </button>
        </Notice>
      )}
      {list.status === 'loaded' && shown.length === 0 && <Empty filters={filters} onChange={setFilters} />}
      {shown.length > 0 && <WorkItemTable workItems={shown} />}
    </>
  );
}

function FilterForm(props: { filters: Filters; workItems: WorkItem[]; onChange: (filters: Filters) => void }) {
  const { filters, workItems, onChange } = props;
  return (
    <search className="filters">
      <Choice
        label="State"
        value={filters.state}
        options={Object.entries(states).map(([value, { label }]) => ({ value, label }))}
        onChange={(state) => onChange({ ...filters, state: state as StateFilter })}
      />
      <Choice
        label="Repository"
        value={filters.repository}
        options={[
          { value: '', label: 'All repositories' },
          ...choices(
            workItems.map((item) => item.repository),
            filters.repository,
          ).map(asOption),
        ]}
        onChange={(repository) => onChange({ ...filters, repository })}
      />
      <Choice
        label="Workflow"
        value={filters.workflow}
        options={[
          { value: '', label: 'All Workflows' },
          ...choices(
            workItems.map((item) => item.workflow),
            filters.workflow,
          ).map(asOption),
        ]}
        onChange={(workflow) => onChange({ ...filters, workflow })}
      />
    </search>
  );
}

type Option = { value: string; label: string };

const asOption = (value: string): Option => ({ value, label: value });

function Choice(props: { label: string; value: string; options: Option[]; onChange: (value: string) => void }) {
  return (
    <label>
      {props.label}
      <select value={props.value} onChange={(event) => props.onChange(event.target.value)}>
        {props.options.map(({ value, label }) => (
          <option key={value} value={value}>
            {label}
          </option>
        ))}
      </select>
    </label>
  );
}

function Empty({ filters, onChange }: { filters: Filters; onChange: (filters: Filters) => void }) {
  if (writeFilters(filters) === '') {
    return <Notice title="No active Work Items" text="Choose another state to see the other Work Items." />;
  }
  return (
    <Notice title="No Work Item matches these filters">
      <button type="button" onClick={() => onChange(readFilters(''))}>
        Show all active Work Items
      </button>
    </Notice>
  );
}

function Notice(props: { title: string; text?: string; role?: 'alert'; children?: ReactNode }) {
  return (
    <div className="notice" role={props.role}>
      <h2>{props.title}</h2>
      {props.text && <p>{props.text}</p>}
      {props.children}
    </div>
  );
}

const addressChanged = 'popstate';

/** The filters in the address of the page, and how to change them. Back and Forward go through the changes. */
function useFilters(): [Filters, (filters: Filters) => void] {
  const search = useSyncExternalStore(
    (changed) => {
      window.addEventListener(addressChanged, changed);
      return () => window.removeEventListener(addressChanged, changed);
    },
    () => window.location.search,
  );
  const setFilters = useCallback((filters: Filters) => {
    window.history.pushState(null, '', window.location.pathname + writeFilters(filters));
    window.dispatchEvent(new PopStateEvent(addressChanged));
  }, []);
  return [readFilters(search), setFilters];
}
