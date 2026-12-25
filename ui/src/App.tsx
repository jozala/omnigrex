import { api } from './api/client';
import { Inbox } from './inbox/Inbox';
import { Behind } from './live/Behind';
import { Overview } from './overview/Overview';
import { NewWorkItem } from './starting/NewWorkItem';
import { UsagePage } from './usage/UsagePage';
import { useLoaded } from './useLoaded';
import { Plan } from './workItem/Plan';
import { WorkItemPage } from './workItem/WorkItemPage';

const inboxPath = '/inbox';
const usagePath = '/usage';

export function App() {
  return (
    <>
      <header className="site-header">
        <a className="brand" href="/">
          Omnigrex
        </a>
        <nav>
          <a href={inboxPath} aria-current={window.location.pathname === inboxPath ? 'page' : undefined}>
            Inbox
          </a>
          <a href={usagePath} aria-current={window.location.pathname === usagePath ? 'page' : undefined}>
            Usage
          </a>
        </nav>
        <SignedIn />
      </header>
      <main>
        <Behind />
        <View />
      </main>
    </>
  );
}

/**
 * What the address names: the inbox, the usage, a plan revision, a Work Item, the form for a new one, or else the
 * overview. The links between them load the application again, so the browser itself takes care of the history and the
 * focus.
 */
function View() {
  const reference = window.location.pathname.match(/^\/work-items\/([^/]+)$/)?.[1];
  const revision = new URLSearchParams(window.location.search).get('plan');
  if (window.location.pathname === inboxPath) {
    return <Inbox />;
  }
  if (window.location.pathname === usagePath) {
    return <UsagePage />;
  }
  if (reference === undefined) {
    return <Overview />;
  }
  if (reference === 'new') {
    return <NewWorkItem />;
  }
  return revision ? <Plan reference={reference} revision={revision} /> : <WorkItemPage reference={reference} />;
}

/** Says as whom the person uses Omnigrex. When that fails, the page itself tells why. */
function SignedIn() {
  const person = useLoaded('me', (signal) => api.GET('/api/me', { signal }));
  return person.status === 'loaded' ? <p className="person">Signed in as {person.data.name}</p> : null;
}
