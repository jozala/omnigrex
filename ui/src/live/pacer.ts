/** How long several changes are gathered into one read. */
const gathered = 300;

/**
 * Says when to read something again of which changes are told: soon after a change, but not while an earlier read is on
 * its way, and not before `pause` milliseconds went by since the last one, however much changes. No change is lost.
 */
export class Pacer {
  readonly #read: () => void;
  readonly #pause: number;
  #reading = false;
  #due: 'no' | 'soon' | 'now' = 'no';
  #ended = Number.NEGATIVE_INFINITY;
  #timer: ReturnType<typeof setTimeout> | undefined;

  /** `read` starts a read, unless it cannot now. Then the next change starts it. */
  constructor(read: () => void, pause: number) {
    this.#read = read;
    this.#pause = pause;
  }

  /** Something changed. */
  changed(): void {
    if (this.#due === 'no') {
      this.#due = 'soon';
    }
    this.#wait();
  }

  /** Something may have changed without a word of it, so the next read is due without a pause. */
  missed(): void {
    this.#due = 'now';
    this.#wait();
  }

  /** A read starts, whoever wanted it, and has every change until now. It takes the place of one that is on its way. */
  started(): void {
    this.#reading = true;
    this.#due = 'no';
    this.stop();
  }

  /** The read that started last ended. */
  settled(): void {
    this.#reading = false;
    this.#ended = Date.now();
    this.#wait();
  }

  stop(): void {
    clearTimeout(this.#timer);
    this.#timer = undefined;
  }

  #wait(): void {
    if (this.#reading || this.#due === 'no' || (this.#timer !== undefined && this.#due === 'soon')) {
      return;
    }
    this.stop();
    const wait = this.#due === 'now' ? 0 : Math.max(gathered, this.#ended + this.#pause - Date.now());
    this.#timer = setTimeout(() => {
      this.#timer = undefined;
      this.#read();
    }, wait);
  }
}
