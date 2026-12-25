import { type ReactNode, useEffect, useRef, useState } from 'react';
import type { ActionResult } from '../api/client';
import { Decided } from '../Decided';
import { notBlank } from '../notBlank';
import type { Answer } from '../useLoaded';
import { useWrites } from '../writes';

/** One way to send the text of a form. `name` is what the text then is, such as `comment`. */
export type Sending = { name: string; send: (text: string, key: string) => Promise<Answer<ActionResult>> };

type Props = {
  label: string;
  hint: string;
  sendings: Sending[];
  /** Called when something was done with the key of the text. `finished` is whether nothing is left to send. */
  onSent: (finished: boolean) => void;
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
    if (decided?.status === 'accepted' || decided?.status === 'done_before') {
      onSent(finished);
    }
  }

  return (
    <form className="writing" onSubmit={(event) => event.preventDefault()}>
      <label>
        {label}
        <textarea
          ref={field}
          rows={3}
          required
          value={text}
          onChange={(event) => {
            notBlank(event);
            setText(event.target.value);
          }}
        />
      </label>
      <p className="meaning">{hint}</p>
      <div className="buttons">
        {sendings.map((candidate) => (
          <button key={candidate.name} type="button" onClick={() => sendAs(candidate)}>
            Send {candidate.name}
          </button>
        ))}
        {children}
      </div>
      <Decided sending={sending} decision={decision} />
    </form>
  );
}
