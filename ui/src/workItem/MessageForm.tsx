import { type ReactNode, useEffect, useId, useRef, useState } from 'react';
import type { ActionResult } from '../api/client';
import { TextField } from '../components/TextField';
import { Button } from '../components/ui/button';
import { Decided } from '../Decided';
import { Words } from '../Markdown';
import type { Answer } from '../useLoaded';
import { type Decision, useWrites } from '../writes';

/**
 * One way to send the text of a form. `name` is what the text then is, such as `comment`, and `refusal` why Omnigrex
 * does not take it now.
 */
export type Sending = {
  name: string;
  refusal?: string;
  send: (text: string, key: string) => Promise<Answer<ActionResult>>;
};

type Props = {
  label: string;
  hint: ReactNode;
  sendings: Sending[];
  /** Called with what Omnigrex decided, also to refuse. `finished` is whether nothing is left to send. */
  onSent: (finished: boolean, decision: Decision) => void;
  /** Whether the person asked for the form, so that it takes the focus. */
  asked?: boolean;
  /** More buttons. */
  children?: ReactNode;
};

/** A text that a person writes, with a button for each way to send it. It keeps what Omnigrex did not take. */
export function MessageForm({ label, hint, sendings, onSent, asked = false, children }: Props) {
  const [text, setText] = useState('');
  const field = useRef<HTMLTextAreaElement>(null);
  const { sending, decision, submit } = useWrites();
  const id = useId();
  const refused = sendings.filter(({ refusal }) => refusal);
  useEffect(() => {
    if (asked) {
      field.current?.focus();
    }
  }, [asked]);

  async function sendAs({ name, send }: Sending) {
    if (!field.current?.reportValidity()) {
      return;
    }
    const decided = await submit({ name, text }, (key) => send(text, key));
    // The person may have written on meanwhile.
    const finished = decided?.status === 'accepted' && field.current?.value === text;
    if (finished) {
      setText('');
    }
    if (decided && decided.status !== 'failed') {
      onSent(finished, decided);
    }
  }

  return (
    <form className="grid min-w-0 gap-2.5" onSubmit={(event) => event.preventDefault()}>
      <TextField ref={field} label={label} required value={text} onChange={setText} />
      <div className="flex flex-wrap items-center gap-2">
        {sendings.map((candidate) => (
          <Button
            key={candidate.name}
            disabled={!!candidate.refusal}
            aria-describedby={candidate.refusal && `${id}-${candidate.name}`}
            onClick={() => sendAs(candidate)}
          >
            Send {candidate.name}
          </Button>
        ))}
        {children}
      </div>
      <p className="text-sm text-muted-foreground wrap-anywhere">{hint}</p>
      {refused.map(({ name, refusal = '' }) => (
        <p key={name} id={`${id}-${name}`} className="text-sm text-muted-foreground wrap-anywhere">
          No {name} now: <Words text={refusal} />
        </p>
      ))}
      <Decided sending={sending} decision={decision} />
    </form>
  );
}
