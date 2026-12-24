import { api } from './api/client';
import { Overview } from './overview/Overview';
import { useLoaded } from './useLoaded';

export function App() {
  return (
    <>
      <header className="site-header">
        <a className="brand" href="/">
          Omnigrex
        </a>
        <SignedIn />
      </header>
      <main>
        <Overview />
      </main>
    </>
  );
}

/** Says as whom the person uses Omnigrex. When that fails, the page itself tells why. */
function SignedIn() {
  const person = useLoaded('me', (signal) => api.GET('/api/me', { signal }));
  return person.status === 'loaded' ? <p className="person">Signed in as {person.data.name}</p> : null;
}
