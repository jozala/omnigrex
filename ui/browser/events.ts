import { createServer, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import type { Page } from '@playwright/test';
import { test as base, type Schemas } from './api';

/** The event stream of Omnigrex as a test plays it. An answer that a test gives in one piece could not stay open, so a server sends it. */
export type Events = {
  /** Tells that the Work Items changed. The test gives the changed answers before. */
  changed: (...references: string[]) => void;
  /** Tells that turns are what runs now, also to who opens the stream later. */
  runs: (...turns: Schemas['RunningTurn'][]) => void;
  /** Ends every open stream, as a restart does. */
  breakOff: () => void;
  /** How the next requests for the stream are answered: with it, not yet, or with the error page of a proxy. */
  answers: (how: 'at once' | 'later' | 'with an error') => void;
  /** How many streams are open. */
  open: () => number;
  /** How often somebody asked for the stream. */
  asked: () => number;
};

type Named = { work_item_changed: Schemas['WorkItemChanged']; running_turns: Schemas['RunningTurns'] };

const written = <Name extends keyof Named>(name: Name, data: Named[Name]) =>
  `event: ${name}\ndata: ${JSON.stringify(data)}\n\n`;

/** The test of api.ts, with an event stream that answers. */
export const test = base.extend<{ events: Events }>({
  events: async ({ page, unanswered: _ }, use) => {
    const streams = new Set<ServerResponse>();
    const waiting = new Set<ServerResponse>();
    let turns: Schemas['RunningTurn'][] = [];
    let how: Parameters<Events['answers']>[0] = 'at once';
    let asked = 0;
    const begin = (response: ServerResponse) => {
      // Chromium holds a connection that it can use again for 5 seconds after the page ended a request on it whose answer
      // was just coming in. A stream that nobody has any more would count as open for so long.
      response.writeHead(200, {
        'Content-Type': 'text/event-stream',
        'Cache-Control': 'no-store',
        Connection: 'close',
      });
      response.write(written('running_turns', { turns }));
      streams.add(response);
    };
    const server = createServer((_request, response) => {
      asked++;
      response.on('close', () => {
        streams.delete(response);
        waiting.delete(response);
      });
      if (how === 'with an error') {
        response.writeHead(502, { 'Content-Type': 'text/html' }).end('<h1>Bad Gateway</h1>');
      } else if (how === 'later') {
        waiting.add(response);
      } else {
        begin(response);
      }
    });
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
    const { port } = server.address() as AddressInfo;
    await page.route('**/api/events', (route) => route.continue({ url: `http://127.0.0.1:${port}/api/events` }));
    const send = (text: string) => {
      for (const stream of streams) {
        stream.write(text);
      }
    };
    await use({
      changed: (...references) => {
        send(references.map((reference) => written('work_item_changed', { work_item: reference })).join(''));
      },
      runs: (...now) => {
        turns = now;
        send(written('running_turns', { turns }));
      },
      breakOff: () => {
        for (const stream of streams) {
          stream.destroy();
        }
      },
      answers: (next) => {
        how = next;
        if (how === 'at once') {
          waiting.forEach(begin);
          waiting.clear();
        }
      },
      open: () => streams.size,
      asked: () => asked,
    });
    server.closeAllConnections();
    await new Promise((resolve) => server.close(resolve));
  },
});

/** What page reads from the API from now on, without the event stream. */
export function readsOf(page: Page) {
  let paths: string[] = [];
  let last = Date.now();
  page.on('request', (request) => {
    const { pathname } = new URL(request.url());
    if (request.method() === 'GET' && pathname.startsWith('/api/') && pathname !== '/api/events') {
      paths.push(pathname);
      last = Date.now();
    }
  });
  return {
    /** How often it read path since the last forget. */
    of: (path: string) => paths.filter((read) => read === path).length,
    all: () => paths,
    /** Forgets the reads so far, once the page has read nothing for a while. */
    forget: async () => {
      const since = Date.now();
      await base.expect.poll(() => Date.now() - Math.max(last, since), { timeout: 15_000 }).toBeGreaterThan(1500);
      paths = [];
    },
  };
}
