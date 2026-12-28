import type { WorkItem } from '../api/client';
import { Disclosure } from '../components/Disclosure';
import { Title } from '../components/Title';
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
    <Disclosure
      name={<h2 className="text-base font-semibold">Other Work Items</h2>}
      bare
      open={state !== ''}
      onOpen={(open) => change({ state: open ? otherStates[0] : '' })}
    >
      {state && (
        <>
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
                  <Title of={item} />{' '}
                  <span className="text-muted-foreground">
                    {item.reference} in {item.repository}
                  </span>
                </li>
              ))}
            </ul>
          </Listed>
        </>
      )}
    </Disclosure>
  );
}
