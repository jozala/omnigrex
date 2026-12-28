import { createServer, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import type { Page, Request } from '@playwright/test';
import { test as base, type Schemas } from './api';

/** The event stream of Omnigrex as a test plays it. An answer that a test gives in one piece could not stay open, so a server sends it. */
export type Events = {
  /**
   * Tells that the Work Items changed. The test gives the changed answers before. The pause that the page makes after a
   * read goes by first, so that the page reads soon and the test does not wait for it.
   */
  changed: (...references: string[]) => Promise<void>;
  /** Tells it at once, also in the pause after a read. */
  changedAtOnce: (...references: string[]) => void;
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

/** The longest pause that a page with Work Items makes between two reads that nobody asked for. */
const pause = 3000;

/** The test of api.ts, with an event stream that answers, and with a clock that the test can put forward. */
export const test = base.extend<{ events: Events }>({
  events: async ({ page, unanswered: _ }, use) => {
    await page.clock.install();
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
    const changedAtOnce: Events['changedAtOnce'] = (...references) =>
      send(references.map((reference) => written('work_item_changed', { work_item: reference })).join(''));
    await use({
      changed: async (...references) => {
        await page.clock.runFor(pause);
        changedAtOnce(...references);
      },
      changedAtOnce,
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

const isStream = (request: Request) => new URL(request.url()).pathname === '/api/events';

/** What page reads from the API from now on, without the event stream. */
export function readsOf(page: Page) {
  let paths: string[] = [];
  const unanswered = new Set<Request>();
  page.on('request', (request) => {
    const { pathname } = new URL(request.url());
    if (request.method() === 'GET' && pathname.startsWith('/api/')) {
      unanswered.add(request);
      if (!isStream(request)) {
        paths.push(pathname);
      }
    }
  });
  // An open stream does not finish, but its answer began.
  page.on('response', (response) => isStream(response.request()) && unanswered.delete(response.request()));
  page.on('requestfinished', (request) => unanswered.delete(request));
  page.on('requestfailed', (request) => unanswered.delete(request));
  /** Waits until page has the answers to its reads, and to its request for the event stream. */
  const answered = async () => {
    await base.expect.poll(() => unanswered.size, { intervals: [10] }).toBe(0);
    await page.evaluate(turns);
  };
  /**
   * Lets time go by for page, in steps so short that it has the answer to each read before the next one is due. It calls
   * `each` before every step.
   */
  const passes = async (milliseconds: number, each = () => {}) => {
    const now = () => page.evaluate(() => Date.now());
    // The clock also goes on by itself, and what a slow machine takes must not come on top.
    const end = (await now()) + milliseconds;
    for (let left = milliseconds; left > 0; left = end - (await now())) {
      each();
      await page.clock.runFor(Math.min(250, left));
      await answered();
    }
  };
  return {
    /** How often it read path since the last forget. */
    of: (path: string) => paths.filter((read) => read === path).length,
    all: () => paths,
    answered,
    passes,
    /** Forgets the reads so far, once the page has nothing left to read. */
    forget: async () => {
      let before: number;
      do {
        before = paths.length;
        await passes(pause);
      } while (paths.length > before);
      paths = [];
    },
  };
}

/** Lets the page work on what came, such as an answer. Messages do not wait for the clock that the test controls. */
const turns = async () => {
  for (let turn = 0; turn < 5; turn++) {
    await new Promise((resolve) => {
      const { port1, port2 } = new MessageChannel();
      port1.onmessage = resolve;
      port2.postMessage(undefined);
    });
  }
};
