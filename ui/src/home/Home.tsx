import { ListFilter } from 'lucide-react';
import { useState } from 'react';
import { api, type InboxEntry, type WorkItem } from '../api/client';
import { Button } from '../components/ui/button';
import { NativeSelect } from '../components/ui/native-select';
import { useNow } from '../facts';
import { Behind } from '../live/Behind';
import { useCurrent } from '../live/useCurrent';
import { type Loaded, latest } from '../useLoaded';
import { useTitle } from '../useTitle';
import { choices, type Filters, narrow } from './filters';
import { NeedsYou } from './NeedsYou';
import { OtherWorkItems } from './OtherWorkItems';
import { Running } from './Running';

type Props = {
  /** Every Work Item that needs a person, which the navigation counts on every page. */
  all: Loaded<{ entries: InboxEntry[] }>;
  filters: Filters;
  change: (changed: Partial<Filters>) => void;
};

const itemOf = ({ work_item }: InboxEntry) => work_item;

/** What needs a person, what runs, and on request the other Work Items, of all repositories (RD-3; decision 0119). */
export function Home({ all, filters, change }: Props) {
  useTitle('Home');
  const now = useNow();
  const { mine, state } = filters;
  const involving = useCurrent(
    mine ? 'mine' : 'none',
    mine ? (signal) => api.GET('/api/inbox', { params: { query: { involving_me: true } }, signal }) : undefined,
    { pause: 2000 },
  );
  // These two add up every model call of every Work Item.
  const active = useCurrent('active', (signal) => api.GET('/api/work-items', { signal }), { pause: 3000 });
  const others = useCurrent(
    state,
    state ? (signal) => api.GET('/api/work-items', { params: { query: { state } }, signal }) : undefined,
    { pause: 3000 },
  );

  const needs = mine ? involving : all;
  const entries = latest(needs)?.entries ?? [];
  // The two reads of the inbox can differ for a moment, and no Work Item stands in both lists even then.
  const waiting = [...(latest(all)?.entries ?? []), ...entries].map(itemOf);
  const needsPerson = new Set(waiting.map(({ reference }) => reference));
  const running = (latest(active)?.work_items ?? []).filter(({ reference }) => !needsPerson.has(reference));
  const other = latest(others)?.work_items ?? [];

  return (
    <div className="redesigned flex min-w-0 flex-col gap-6 text-sm leading-normal wrap-anywhere md:gap-8 md:px-6 md:py-2">
      <Behind />
      <FilterBar filters={filters} workItems={[...waiting, ...running, ...other]} change={change} />
      <NeedsYou needs={needs} entries={entries} filters={filters} change={change} now={now} />
      <Running
        // It waits for the inbox, without which it would show what needs a person, too.
        active={active.status === 'loaded' && all.status === 'loading' ? all : active}
        inboxKnown={latest(all) !== undefined}
        workItems={running}
        shown={narrow(running, filters)}
        now={now}
      />
      <OtherWorkItems others={others} workItems={other} filters={filters} change={change} />
    </div>
  );
}

type BarProps = { filters: Filters; workItems: WorkItem[]; change: Props['change'] };

/** The title with the filters for all lists beside it (RD-9). On a phone they are behind a button. */
function FilterBar({ filters: { repository, workflow }, workItems, change }: BarProps) {
  const filtered = repository !== '' || workflow !== '';
  const [open, setOpen] = useState(filtered);
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-3">
      <h1 className="me-auto text-xl leading-tight font-bold md:text-2xl">Home</h1>
      <Button aria-expanded={open} aria-controls="filters" className="md:hidden" onClick={() => setOpen(!open)}>
        <ListFilter />
        Filter
      </Button>
      <search id="filters" className={`${open ? 'flex' : 'hidden'} gap-2 max-md:w-full max-md:flex-col md:flex`}>
        <Choice
          name="Repository"
          all="All repositories"
          value={repository}
          values={workItems.map((item) => item.repository)}
          onChange={(repository) => change({ repository })}
        />
        <Choice
          name="Workflow"
          all="All Workflows"
          value={workflow}
          values={workItems.map((item) => item.workflow)}
          onChange={(workflow) => change({ workflow })}
        />
      </search>
      {filtered && (
        <Button className="max-md:w-full" onClick={() => change({ repository: '', workflow: '' })}>
          Reset filters
        </Button>
      )}
    </div>
  );
}

type ChoiceProps = {
  name: string;
  /** What the choice of nothing is called. */
  all: string;
  value: string;
  values: (string | undefined)[];
  onChange: (value: string) => void;
};

function Choice({ name, all, value, values, onChange }: ChoiceProps) {
  return (
    <NativeSelect
      aria-label={name}
      className="w-full md:w-auto md:max-w-64"
      value={value}
      onChange={(event) => onChange(event.target.value)}
    >
      <option value="">{all}</option>
      {choices(values, value).map((offered) => (
        <option key={offered}>{offered}</option>
      ))}
    </NativeSelect>
  );
}
