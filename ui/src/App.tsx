import { CSPProvider } from '@base-ui/react/csp-provider';
import { type ReactNode, useState } from 'react';
import { api } from './api/client';
import { AppShell } from './components/AppShell';
import { Home } from './home/Home';
import { useFilters } from './home/useFilters';
import { Behind } from './live/Behind';
import { useCurrent } from './live/useCurrent';
import { NewWorkItem } from './starting/NewWorkItem';
import { UsagePage } from './usage/UsagePage';
import { latest } from './useLoaded';
import { Plan } from './workItem/Plan';
import { WorkItemPage } from './workItem/WorkItemPage';

/**
 * The page that the address names. The links between the pages load the application again, so the browser itself takes
 * care of the history and the focus.
 */
export function App() {
  const path = window.location.pathname;
  const page = pageAt(path);
  const [filters, change] = useFilters();
  const { mine } = filters;
  // Somebody who asks for all that waits again gets it anew, since it may be old when reading it failed meanwhile.
  const [asked, setAsked] = useState({ mine, version: 0 });
  if (asked.mine !== mine) {
    setAsked({ mine, version: mine ? asked.version : asked.version + 1 });
  }
  // The navigation counts them on every page. Home shows the same ones, unless it shows only those of the person.
  const waiting = useCurrent('waiting', (signal) => api.GET('/api/inbox', { signal }), {
    // As long as that of the active Work Items, so that a change reaches both lists of Home together.
    pause: 3000,
    version: asked.version,
    aside: page !== undefined || mine,
  });
  return (
    // The policy blocks the style elements that Base UI would add.
    <CSPProvider disableStyleElements>
      <AppShell path={path} waiting={latest(waiting)?.entries.length ?? 0}>
        {page ?? <Home all={waiting} filters={filters} change={change} />}
      </AppShell>
    </CSPProvider>
  );
}

/** The usage, a plan revision, a Work Item, or the form for a new one, or else nothing, which is Home. */
function pageAt(path: string): ReactNode | undefined {
  const reference = path.match(/^\/work-items\/([^/]+)$/)?.[1];
  const revision = new URLSearchParams(window.location.search).get('plan');
  if (reference === 'new') {
    return <NewWorkItem />;
  }
  if (reference && revision) {
    return <Plan reference={reference} revision={revision} />;
  }
  if (path === '/usage' || reference) {
    // Its contents follow what changes, so it says when they do not.
    return (
      <>
        <Behind />
        {reference ? <WorkItemPage reference={reference} /> : <UsagePage />}
      </>
    );
  }
  return undefined;
}
