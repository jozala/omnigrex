import { type ReactNode, useEffect, useRef, useState } from 'react';
import type { ActionResult } from '../api/client';
import { Decided } from '../Decided';
import type { Answer } from '../useLoaded';
import { type Decision, useWrites } from '../writes';

/** One way to send the text of a form. `name` is what the text then is, such as `comment`. */
export type Sending = { name: string; send: (text: string, key: string) => Promise<Answer<ActionResult>> };

type Props = {
  label: string;
  hint: string;
  sendings: Sending[];
  /** Called when Omnigrex has what the person wrote. */
  onSent: (decision: Decision) => void;
  /** Whether the person asked for the form, so that it takes the focus. */
  asked?: boolean;
  /** More buttons. */
  children?: ReactNode;
};

/** A text that a person writes, with a button for each way to send it. It keeps the text until Omnigrex has it. */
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
    const decided = await submit({ name, text }, (key) => send(text, key));
    if (decided?.status === 'accepted' || decided?.status === 'done_before') {
      setText('');
      onSent(decided);
    }
  }

  return (
    <form className="writing" onSubmit={(event) => event.preventDefault()}>
      <label>
        {label}
        <textarea
          ref={field}
          rows={3}
          value={text}
          readOnly={sending}
          onChange={(event) => setText(event.target.value)}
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
