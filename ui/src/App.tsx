import { CSPProvider } from '@base-ui/react/csp-provider';
import { type ReactNode, useReducer } from 'react';
import { api } from './api/client';
import { AppShell } from './components/AppShell';
import { Inbox, useMine } from './inbox/Inbox';
import { Behind } from './live/Behind';
import { useCurrent } from './live/useCurrent';
import { Overview } from './overview/Overview';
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
  const [mine, setMine] = useMine();
  const [version, readAgain] = useReducer((before: number) => before + 1, 0);
  // The navigation counts them on every page. The inbox shows the same ones, unless it shows only those of the person.
  const waiting = useCurrent('waiting', (signal) => api.GET('/api/inbox', { signal }), {
    pause: 2000,
    version,
    aside: path !== '/inbox' || mine,
  });
  const showMine = (next: boolean) => {
    setMine(next);
    if (!next) {
      // Somebody asked for all of them, which may be old when reading them failed meanwhile.
      readAgain();
    }
  };
  return (
    // The policy blocks the style elements that Base UI would add.
    <CSPProvider disableStyleElements>
      <AppShell path={path} waiting={latest(waiting)?.entries.length ?? 0}>
        {path === '/inbox' ? (
          <Following>
            <Inbox all={waiting} mine={mine} setMine={showMine} />
          </Following>
        ) : (
          <View path={path} />
        )}
      </AppShell>
    </CSPProvider>
  );
}

/** A page whose contents follow what changes, so it says when they do not. */
function Following({ children }: { children: ReactNode }) {
  return (
    <>
      <Behind />
      {children}
    </>
  );
}

/** The usage, a plan revision, a Work Item, the form for a new one, or else the overview. */
function View({ path }: { path: string }) {
  const reference = path.match(/^\/work-items\/([^/]+)$/)?.[1];
  const revision = new URLSearchParams(window.location.search).get('plan');
  if (reference === 'new') {
    return <NewWorkItem />;
  }
  if (reference && revision) {
    return <Plan reference={reference} revision={revision} />;
  }
  return (
    <Following>
      {path === '/usage' ? <UsagePage /> : reference ? <WorkItemPage reference={reference} /> : <Overview />}
    </Following>
  );
}
