import { ListFilter } from 'lucide-react';
import { type Ref, useRef, useState } from 'react';
import { api, type InboxEntry, type WorkItem } from '../api/client';
import { Button } from '../components/ui/button';
import { NativeSelect } from '../components/ui/native-select';
import { useNow } from '../facts';
import { Behind } from '../live/Behind';
import { useCurrent } from '../live/useCurrent';
import { type Loaded, latest } from '../useLoaded';
import { useTitle } from '../useTitle';
import { choices, type Filters, narrow, writeFilters } from './filters';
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
    { pause: 3000 },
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
  const shownEntries = entries.filter((entry) => narrow([itemOf(entry)], filters).length > 0);
  // What "Needs you" shows is never under "Running", too. Beyond that, an inbox that may be old hides nothing.
  const inboxKnown = all.status === 'loaded' && !all.outdated;
  const waiting = [...(inboxKnown ? all.data.entries : []), ...shownEntries].map(itemOf);
  const needsPerson = new Set(waiting.map(({ reference }) => reference));
  const activeItems = latest(active)?.work_items ?? [];
  const running = activeItems.filter(({ reference }) => !needsPerson.has(reference));
  const other = latest(others)?.work_items ?? [];
  const everyItem = [...[...(latest(all)?.entries ?? []), ...entries].map(itemOf), ...activeItems, ...other];
  // It waits for the inbox, without which it would show what needs a person, too.
  const runs = active.status === 'loaded' && all.status === 'loading' ? all : active;
  const lists = [
    { name: 'Needs you', loaded: needs, items: entries.map(itemOf) },
    { name: 'Running', loaded: runs, items: running },
    ...(state ? [{ name: 'Other Work Items', loaded: others, items: other }] : []),
  ];

  return (
    <div className="redesigned flex min-w-0 flex-col gap-6 text-sm leading-normal wrap-anywhere md:gap-8 md:px-6 md:py-2">
      <Behind />
      <Told
        choice={writeFilters({ ...filters, order: 'newest' })}
        filtered={isFiltered(filters)}
        loading={lists.some(({ loaded }) => loaded.status === 'loading')}
        lists={lists
          // One that could not be loaded says so itself.
          .filter(({ loaded }) => latest<unknown>(loaded) !== undefined)
          .map(({ name, items }) => ({ name, count: narrow(items, filters).length }))}
      />
      <FilterBar filters={filters} workItems={everyItem} change={change} />
      <NeedsYou needs={needs} entries={entries} shown={shownEntries} mine={mine} change={change} now={now} />
      <Running active={runs} inboxKnown={inboxKnown} workItems={running} shown={narrow(running, filters)} now={now} />
      <OtherWorkItems others={others} workItems={other} filters={filters} change={change} />
    </div>
  );
}

/** Whether a filter for all lists is chosen. */
const isFiltered = ({ repository, workflow }: Filters) => repository !== '' || workflow !== '';

type ToldProps = {
  /** What the person chose, in one text. */
  choice: string;
  /** Whether a filter for all lists is among it. */
  filtered: boolean;
  loading: boolean;
  /** How many Work Items each list shows. */
  lists: { name: string; count: number }[];
};

/**
 * Tells who hears the page what the lists show after a choice of a filter. It is quiet until the first one, and at an
 * update.
 */
function Told({ choice, filtered, loading, lists }: ToldProps) {
  const [told, setTold] = useState({ choice, text: '' });
  if (!loading && told.choice !== choice) {
    const nothing = filtered && lists.length > 0 && lists.every(({ count }) => count === 0);
    const text = nothing
      ? 'Nothing matches the filters.'
      : lists.map(({ name, count }) => `${name}: ${count}.`).join(' ');
    setTold({ choice, text });
  }
  return (
    <p role="status" className="sr-only">
      {/* A new element is told also when its words are those of the one before. */}
      <span key={told.choice}>{told.text}</span>
    </p>
  );
}

type BarProps = { filters: Filters; workItems: WorkItem[]; change: Props['change'] };

/** The title with the filters for all lists beside it (RD-9). On a phone they are behind a button. */
function FilterBar({ filters, workItems, change }: BarProps) {
  const { repository, workflow } = filters;
  const filtered = isFiltered(filters);
  const [open, setOpen] = useState(filtered);
  const button = useRef<HTMLButtonElement>(null);
  const first = useRef<HTMLSelectElement>(null);
  const reset = () => {
    change({ repository: '', workflow: '' });
    // The button that had the focus goes.
    (first.current?.checkVisibility() ? first : button).current?.focus();
  };
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-3">
      <h1 className="me-auto text-xl leading-tight font-bold md:text-2xl">Home</h1>
      <Button
        ref={button}
        aria-expanded={open}
        aria-controls="filters"
        className="md:hidden"
        onClick={() => setOpen(!open)}
      >
        <ListFilter />
        Filter
      </Button>
      <search id="filters" className={`${open ? 'flex' : 'hidden'} gap-2 max-md:w-full max-md:flex-col md:flex`}>
        <Choice
          ref={first}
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
        <Button className="max-md:w-full" onClick={reset}>
          Reset filters
        </Button>
      )}
    </div>
  );
}

type ChoiceProps = {
  ref?: Ref<HTMLSelectElement>;
  name: string;
  /** What the choice of nothing is called. */
  all: string;
  value: string;
  values: (string | undefined)[];
  onChange: (value: string) => void;
};

function Choice({ ref, name, all, value, values, onChange }: ChoiceProps) {
  return (
    <NativeSelect
      ref={ref}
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
