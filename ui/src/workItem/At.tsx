/** When something happened, in the time zone and the language of the person. */
export function At({ time }: { time: string }) {
  const at = new Date(time);
  return (
    <time dateTime={time} title={at.toLocaleString()}>
      {at.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}
    </time>
  );
}
