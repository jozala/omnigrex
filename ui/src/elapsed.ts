const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;

/** The time from `from` to `to`, in milliseconds, in its two largest units, such as `2 h 5 min`. */
export function elapsed(from: number, to: number): string {
  const time = Math.max(0, to - from);
  if (time < minute) {
    return 'less than 1 min';
  }
  if (time < hour) {
    return `${Math.floor(time / minute)} min`;
  }
  if (time < day) {
    return withRest(Math.floor(time / hour), 'h', Math.floor((time % hour) / minute), 'min');
  }
  return withRest(Math.floor(time / day), 'd', Math.floor((time % day) / hour), 'h');
}

function withRest(count: number, unit: string, rest: number, restUnit: string): string {
  return rest === 0 ? `${count} ${unit}` : `${count} ${unit} ${rest} ${restUnit}`;
}
