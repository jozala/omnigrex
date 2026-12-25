/** An event of a stream of server-sent events: its name, and its data as it came. */
export type StreamEvent = { name: string; data: string };

/** Splits the events that a stream has so far from the beginning of the next one. Comments are left out. */
export function eventsIn(text: string): { events: StreamEvent[]; rest: string } {
  const blocks = text.split('\n\n');
  const rest = blocks.pop() ?? '';
  const events = blocks.flatMap((block) => {
    const event = { name: '', data: '' };
    for (const line of block.split('\n')) {
      const [, field, value = ''] = line.match(/^(event|data): ?(.*)$/) ?? [];
      if (field === 'event') {
        event.name = value;
      } else if (field === 'data') {
        event.data += value;
      }
    }
    return event.name ? [event] : [];
  });
  return { events, rest };
}

/**
 * How long to wait before the next try, after `failures` tries failed one after another: about a second at first, and
 * about a minute in the end. `chance`, from 0 to 1, keeps the open pages from trying all at once.
 */
export function pauseAfter(failures: number, chance: number): number {
  return Math.min(60_000, 1000 * 2 ** (failures - 1)) * (0.5 + chance / 2);
}
