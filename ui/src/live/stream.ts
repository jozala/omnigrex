import { api, type RunningTurn } from '../api/client';
import { eventsIn, pauseAfter, type StreamEvent } from './events';

/** A part of the page that shows what changes. */
export type Listener = {
  /** The Work Item changed. */
  changed: (reference: string) => void;
  /** Anything may have changed without a word of it. */
  missed: () => void;
};

/** What the page shows of the stream: what runs, and whether the page is behind for so long that it has to say so. */
export type Live = { turns: RunningTurn[]; behind: boolean };

/** Omnigrex sends a line at least every 15 seconds, so after this time without one the connection is dead. */
const silence = 40_000;
/** A stream that ended sooner than this was no success, so the pause before the next try goes on growing. */
const lasting = 20_000;
/** After how long without what changes the page says so. */
const behindAfter = 30_000;
/** How long a tab that is shown again waits for the stream before it reads without it. */
const openingTime = 3000;

/**
 * The one event stream of the application (UI-Q36). It is open while a part of the page listens and a person sees the tab.
 * A stream that ends or cannot be opened is tried again with growing pauses, and says nothing of that itself.
 */
class Stream {
  #listeners = new Set<Listener>();
  #watchers = new Set<() => void>();
  #live: Live = { turns: [], behind: false };
  #connection: AbortController | undefined;
  #retry: ReturnType<typeof setTimeout> | undefined;
  #late: ReturnType<typeof setTimeout> | undefined;
  #behind: ReturnType<typeof setTimeout> | undefined;
  #failures = 0;
  #open = false;
  /** The readers whose last read of what changed failed. */
  #unread = new Set<object>();

  /** Tells listener what changes until the returned function is called. */
  readonly listen = (listener: Listener): (() => void) => {
    this.#listeners.add(listener);
    if (this.#listeners.size === 1) {
      document.addEventListener('visibilitychange', this.#seen);
      window.addEventListener('online', this.#online);
      this.#start();
    }
    return () => {
      this.#listeners.delete(listener);
      if (this.#listeners.size === 0) {
        document.removeEventListener('visibilitychange', this.#seen);
        window.removeEventListener('online', this.#online);
        this.#stop();
      }
    };
  };

  /** Calls watcher when `now` changes, until the returned function is called. */
  readonly watch = (watcher: () => void): (() => void) => {
    this.#watchers.add(watcher);
    return () => this.#watchers.delete(watcher);
  };

  readonly now = (): Live => this.#live;

  /**
   * Tells whether a read of what changed succeeded. After one that failed, the stream begins again, and with it every read,
   * so that there is one pause for all. The page is current once no reader is left whose last read failed.
   */
  read(reader: object, succeeded: boolean): void {
    if (!succeeded) {
      this.#unread.add(reader);
      if (this.#open) {
        this.#broken();
      }
      return;
    }
    this.#unread.delete(reader);
    if (this.#open && this.#unread.size === 0) {
      this.#current();
    }
  }

  readonly #seen = () => {
    this.#stop();
    if (document.visibilityState === 'hidden') {
      return;
    }
    this.#failures = 0;
    this.#start();
    this.#late = setTimeout(() => this.#tellMissed(), openingTime);
  };

  readonly #online = () => {
    if (!this.#open && document.visibilityState !== 'hidden') {
      this.#connect();
    }
  };

  #start(): void {
    if (document.visibilityState !== 'hidden') {
      this.#fallBehind();
      this.#connect();
    }
  }

  #stop(): void {
    this.#connection?.abort();
    this.#connection = undefined;
    this.#open = false;
    clearTimeout(this.#retry);
    clearTimeout(this.#late);
    this.#current();
    this.#show({ turns: [] });
  }

  async #connect(): Promise<void> {
    clearTimeout(this.#retry);
    this.#connection?.abort();
    const connection = new AbortController();
    this.#connection = connection;
    let heard = setTimeout(() => connection.abort(), silence);
    try {
      const { data, response } = await api.GET('/api/events', { parseAs: 'stream', signal: connection.signal });
      if (data && response.headers.get('Content-Type')?.startsWith('text/event-stream') && !connection.signal.aborted) {
        this.#opened();
        const opened = Date.now();
        const reader = data.pipeThrough(new TextDecoderStream()).getReader();
        let text = '';
        for (let part = await reader.read(); !part.done; part = await reader.read()) {
          clearTimeout(heard);
          heard = setTimeout(() => connection.abort(), silence);
          if (Date.now() - opened > lasting) {
            this.#failures = 0;
          }
          const { events, rest } = eventsIn(text + part.value);
          text = rest;
          events.forEach(this.#take);
        }
      }
    } catch {
      // There was no answer, or it broke off.
    }
    clearTimeout(heard);
    // Whoever ended this connection on purpose took another one, or none, in its place.
    if (this.#connection === connection) {
      this.#broken();
    }
  }

  #opened(): void {
    this.#open = true;
    if (this.#unread.size === 0) {
      this.#current();
    }
    this.#tellMissed();
  }

  #broken(): void {
    this.#connection?.abort();
    this.#connection = undefined;
    this.#open = false;
    this.#show({ turns: [] });
    this.#fallBehind();
    this.#failures++;
    this.#retry = setTimeout(() => this.#connect(), pauseAfter(this.#failures, Math.random()));
  }

  readonly #take = ({ name, data }: StreamEvent) => {
    if (name === 'running_turns') {
      this.#show({ turns: JSON.parse(data).turns });
    } else if (name === 'work_item_changed') {
      const { work_item: reference } = JSON.parse(data);
      for (const listener of this.#listeners) {
        listener.changed(reference);
      }
    }
  };

  #tellMissed(): void {
    clearTimeout(this.#late);
    for (const listener of this.#listeners) {
      listener.missed();
    }
  }

  /** From now on the page misses what changes. */
  #fallBehind(): void {
    this.#behind ??= setTimeout(() => this.#show({ behind: true }), behindAfter);
  }

  #current(): void {
    clearTimeout(this.#behind);
    this.#behind = undefined;
    this.#show({ behind: false });
  }

  #show(changed: Partial<Live>): void {
    const next = { ...this.#live, ...changed };
    if (next.behind === this.#live.behind && next.turns.length === 0 && this.#live.turns.length === 0) {
      return;
    }
    this.#live = next;
    for (const watcher of this.#watchers) {
      watcher();
    }
  }
}

export const stream = new Stream();
