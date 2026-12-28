import { useState } from 'react';
import { type ActionResult, api, type Mirror, type MirrorFailure } from '../api/client';
import { ExternalLink } from '../components/ExternalLink';
import { aloneLink } from '../components/links';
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
          <button type="button" disabled={refused} onClick={create}>
            Create a new {mirror.kind}
          </button>
          <form
            className="writing row"
            onSubmit={(event) => {
              event.preventDefault();
              link();
            }}
          >
            <label>
              {mirror.kind} number
              <input
                type="number"
                required
                min={1}
                step={1}
                value={number}
                onChange={(event) => setNumber(event.target.value)}
              />
            </label>
            <button type="submit" disabled={refused}>
              Link this {mirror.kind}
            </button>
          </form>
          {mirror.reason && (
            <p className="reason meaning">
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
    <Notice key={part} role="alert" title={parts[part]}>
      <p className="reason">
        <Words text={reason} />
      </p>
      <p>{advice}</p>
      <p className="meaning">
        Since <At time={failed_at} />
      </p>
    </Notice>
  ));
}
