import { api } from './api/client';
import { Overview } from './overview/Overview';
import { UsagePage } from './usage/UsagePage';
import { useLoaded } from './useLoaded';
import { Plan } from './workItem/Plan';
import { WorkItemPage } from './workItem/WorkItemPage';

export function App() {
  return (
    <>
      <header className="site-header">
        <a className="brand" href="/">
          Omnigrex
        </a>
        <a href="/usage">Usage</a>
        <SignedIn />
      </header>
      <main>
        <View />
      </main>
    </>
  );
}

/**
 * What the address names: the usage, a plan revision, a Work Item, or else the overview. The links between them load the
 * application again, so the browser itself takes care of the history and the focus.
 */
function View() {
  if (window.location.pathname === '/usage') {
    return <UsagePage />;
  }
  const reference = window.location.pathname.match(/^\/work-items\/([^/]+)$/)?.[1];
  const revision = new URLSearchParams(window.location.search).get('plan');
  if (reference === undefined) {
    return <Overview />;
  }
  return revision ? <Plan reference={reference} revision={revision} /> : <WorkItemPage reference={reference} />;
}

/** Says as whom the person uses Omnigrex. When that fails, the page itself tells why. */
function SignedIn() {
  const person = useLoaded('me', (signal) => api.GET('/api/me', { signal }));
  return person.status === 'loaded' ? <p className="person">Signed in as {person.data.name}</p> : null;
}
