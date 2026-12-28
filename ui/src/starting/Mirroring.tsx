import { useId, useState } from 'react';
import { type ActionResult, api, type Mirror, type MirrorFailure } from '../api/client';
import { ExternalLink } from '../components/ExternalLink';
import { aloneLink } from '../components/links';
import { fieldLook, labelLook } from '../components/TextField';
import { Button } from '../components/ui/button';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import { Notice } from '../Notice';
import type { Answer } from '../useLoaded';
import { At } from '../workItem/At';
import { factName } from '../workItem/Facts';
import { useWrites } from '../writes';

/** What mirrors the Work Item on the code host, or how it gets that (UI-Q15). The API has the word for it. */
export function MirroredTo(props: { reference: string; mirror: Mirror; readAgain: () => void }) {
  const { reference, mirror, readAgain } = props;
  const { sending, decision, write } = useWrites();
  const [number, setNumber] = useState('');
  const why = useId();

  async function ask(content: unknown, send: (key: string) => Promise<Answer<ActionResult>>) {
    if (mirror.key === undefined) {
      return;
    }
    // Both give the Work Item what mirrors it, so without an answer to one, neither may be done a second time.
    const decided = await write('mirror', mirror.key, send, content);
    if (decided && decided.status !== 'failed') {
      readAgain();
    }
  }
  const create = () =>
    ask('create', (key) =>
      api.POST('/api/work-items/{reference}/mirror', {
        params: { path: { reference }, header: { 'Idempotency-Key': key } },
      }),
    );
  const link = () => {
    const body = { number: Number(number) };
    ask(body, (key) =>
      api.POST('/api/work-items/{reference}/mirror/link', {
        params: { path: { reference }, header: { 'Idempotency-Key': key } },
        body,
      }),
    );
  };

  // The API gives the key while one can be created or linked.
  const refused = mirror.key === undefined;
  return (
    <section aria-labelledby="mirror" className="grid min-w-0 gap-1">
      <h2 id="mirror" className={factName}>
        {mirror.kind}
      </h2>
      {mirror.url && (
        <p className="font-medium wrap-anywhere">
          <ExternalLink href={mirror.url} className={aloneLink}>
            {mirror.name}
          </ExternalLink>
        </p>
      )}
      {mirror.pending && <p>The {mirror.kind} is being created.</p>}
      {!mirror.url && !mirror.pending && (
        <>
          <Button
            className="mt-1 justify-self-start"
            disabled={refused}
            aria-describedby={mirror.reason && why}
            onClick={create}
          >
            Create a new {mirror.kind}
          </Button>
          <form
            className="mt-2 grid max-w-md min-w-0 grid-cols-[minmax(0,1fr)_auto] items-end gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              link();
            }}
          >
            <label className={labelLook}>
              {mirror.kind} number
              <input
                type="number"
                required
                min={1}
                step={1}
                className={fieldLook}
                value={number}
                onChange={(event) => setNumber(event.target.value)}
              />
            </label>
            <Button type="submit" disabled={refused} aria-describedby={mirror.reason && why}>
              Link this {mirror.kind}
            </Button>
          </form>
          {mirror.reason && (
            <p id={why} className="mt-1 text-sm text-muted-foreground first-letter:uppercase">
              <Words text={mirror.reason} />
            </p>
          )}
        </>
      )}
      <Decided sending={sending} decision={decision} />
    </section>
  );
}

const parts: Record<MirrorFailure['part'], string> = {
  conversation: 'The conversation is not mirrored',
  work_item: 'The title, the description, and the state are not mirrored',
  reviews: 'The Reviews are not posted on the Change Proposal',
};

/** The parts of the mirroring that do not work, with what a person can do about each (UI-Q41). */
export function MirrorFailures({ failures = [] }: { failures?: MirrorFailure[] }) {
  return failures.map(({ part, reason, advice, failed_at }) => (
    <Notice key={part} role="alert" title={parts[part]} reason={reason}>
      <p>{advice}</p>
      <p className="text-muted-foreground">
        Since <At time={failed_at} />
      </p>
    </Notice>
  ));
}
