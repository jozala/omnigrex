import { elapsed } from '../elapsed';
import { useNow } from '../facts';

/** When something happened, in the time zone and the language of the person. */
export function At({ time }: { time: string }) {
  const at = new Date(time);
  return (
    <time dateTime={time} className="whitespace-nowrap" title={at.toLocaleString()}>
      {at.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}
    </time>
  );
}

/** How long ago the time at was, which goes on while the page is open. */
export function Since({ at }: { at: string }) {
  return elapsed(Date.parse(at), useNow());
}
