import { ChevronRight } from 'lucide-react';
import type { WorkItem } from '../api/client';
import { NativeSelect } from '../components/ui/native-select';
import { states } from '../states';
import type { Loaded } from '../useLoaded';
import { type Filters, narrow, type Order, type OtherState, orders, otherStates, sorted } from './filters';
import { box, Listed, whyEmpty } from './Part';

type Props = {
  others: Loaded<unknown>;
  workItems: WorkItem[];
  filters: Filters;
  change: (changed: Partial<Filters>) => void;
};

const orderNames: Record<Order, string> = { newest: 'Newest first', oldest: 'Oldest first', title: 'By title' };

/** The Work Items in one of the states that are neither active nor stopped, which open on request (UI-Q29). */
export function OtherWorkItems({ others, workItems, filters, change }: Props) {
  const { state, order } = filters;
  const shown = sorted(narrow(workItems, filters), order);
  return (
    <details
      className="group"
      open={state !== ''}
      onToggle={({ currentTarget: { open } }) => {
        // The address can have opened or closed it, too.
        if (open !== (state !== '')) {
          change({ state: open ? otherStates[0] : '' });
        }
      }}
    >
      <summary className="flex min-h-11 w-fit cursor-pointer items-center gap-2">
        <ChevronRight className="size-4 transition-transform group-open:rotate-90 motion-reduce:transition-none" />
        <h2 className="text-base font-semibold">Other Work Items</h2>
      </summary>
      {state && (
        <div className="flex flex-col gap-3 pt-1">
          <div className="flex flex-wrap items-center gap-2">
            <NativeSelect
              aria-label="State"
              className="max-md:grow"
              value={state}
              onChange={(event) => change({ state: event.target.value as OtherState })}
            >
              {otherStates.map((offered) => (
                <option key={offered} value={offered}>
                  {states[offered].label}
                </option>
              ))}
            </NativeSelect>
            <NativeSelect
              aria-label="Order"
              className="max-md:grow"
              value={order}
              onChange={(event) => change({ order: event.target.value as Order })}
            >
              {orders.map((offered) => (
                <option key={offered} value={offered}>
                  {orderNames[offered]}
                </option>
              ))}
            </NativeSelect>
          </div>
          <p className="text-muted-foreground">
            {states[state].label}: {states[state].meaning}
          </p>
          <Listed
            of={others}
            what="These Work Items"
            empty={whyEmpty(shown, workItems.length, `No Work Item is ${states[state].label.toLowerCase()}.`)}
          >
            <ul className={box}>
              {shown.map((item) => (
                <li
                  key={item.reference}
                  className="flex flex-col gap-x-6 gap-y-1 border-b border-border px-4 py-3 last:border-b-0 md:flex-row md:justify-between md:px-5"
                >
                  <a
                    href={`/work-items/${item.reference}`}
                    className="font-semibold text-foreground hover:underline max-md:-my-3 max-md:py-3"
                  >
                    {item.title}
                  </a>{' '}
                  <span className="text-muted-foreground">
                    {item.reference} in {item.repository}
                  </span>
                </li>
              ))}
            </ul>
          </Listed>
        </div>
      )}
    </details>
  );
}
