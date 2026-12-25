import { useId, useRef, useState } from 'react';
import { type Answer, api, type Question } from '../api/client';
import { Decided } from '../Decided';
import { Markdown, Words } from '../Markdown';
import { useWrites } from '../writes';

type Props = { workItem: string; round: string; questions: Question[]; onSent: () => void };

type Given = Omit<Answer, 'question'>;

/** The open questions of a round, which one submission answers (UI-Q9). It asks before it leaves one out (UI-Q39). */
export function AnswerForm({ workItem, round, questions, onSent }: Props) {
  const [given, setGiven] = useState<Record<string, Given>>({});
  const [sent, setSent] = useState(false);
  const confirmation = useRef<HTMLDialogElement>(null);
  const confirmed = useId();
  const { sending, decision, submit } = useWrites();

  const answers = questions.flatMap(({ id }) => answerOf(id, given[id]));
  const unanswered = questions.filter(({ id }) => !answers.some(({ question }) => question === id));

  async function send() {
    confirmation.current?.close();
    const decided = await submit(answers, (key) =>
      api.POST('/api/work-items/{reference}/answers', {
        params: { path: { reference: workItem }, header: { 'Idempotency-Key': key } },
        body: { target: round, answers },
      }),
    );
    if (decided?.status === 'accepted' || decided?.status === 'done_before') {
      // The round is answered. The page shows it so once it has read its data again.
      setSent(true);
      onSent();
    }
  }

  return (
    <form className="writing" onSubmit={(event) => event.preventDefault()}>
      {questions.map((question) => (
        <Answering
          key={question.id}
          question={question}
          given={given[question.id] ?? {}}
          fixed={sending || sent}
          onChange={(next) => setGiven((before) => ({ ...before, [question.id]: next }))}
        />
      ))}
      <div className="buttons">
        <button
          type="button"
          disabled={sent}
          onClick={() => (unanswered.length === 0 ? send() : confirmation.current?.showModal())}
        >
          Send answers
        </button>
      </div>
      <Decided sending={sending} decision={decision} />
      <dialog ref={confirmation} aria-labelledby={confirmed}>
        <h2 id={confirmed}>
          {unanswered.length} of {questions.length} questions {unanswered.length === 1 ? 'is' : 'are'} unanswered
        </h2>
        <ul className="unanswered">
          {unanswered.map(({ id, text }) => (
            <li key={id}>
              <Words text={text} />
            </li>
          ))}
        </ul>
        <p>The agent goes on without an answer to them. It is told that they are open, and may ask again.</p>
        <div className="buttons">
          <button type="button" onClick={() => confirmation.current?.close()}>
            Back
          </button>
          <button type="button" onClick={send}>
            Send anyway
          </button>
        </div>
      </dialog>
    </form>
  );
}

/** The answer to a question, if there is one. Blanks are none. */
function answerOf(question: string, { option, text = '' }: Given = {}): Answer[] {
  const written = text.trim() !== '';
  return option || written ? [{ question, ...(option && { option }), ...(written && { text }) }] : [];
}

function Answering(props: { question: Question; given: Given; fixed: boolean; onChange: (given: Given) => void }) {
  const { question, given, fixed, onChange } = props;
  const asked = useId();
  return (
    <fieldset aria-labelledby={asked}>
      <div id={asked}>
        <Markdown text={question.text} />
      </div>
      {question.options && (
        <div className="options">
          {question.options.map(({ id, label }) => (
            <button
              key={id}
              type="button"
              aria-pressed={given.option === id}
              disabled={fixed}
              // A second click takes the choice back, for an answer in words alone.
              onClick={() => onChange({ ...given, option: given.option === id ? undefined : id })}
            >
              {label}
              {id === question.recommended && <span className="meaning"> (recommended)</span>}
            </button>
          ))}
        </div>
      )}
      <label>
        {question.options ? 'More about your choice, or another answer' : 'Your answer'}
        <textarea
          rows={2}
          value={given.text ?? ''}
          readOnly={fixed}
          onChange={(event) => onChange({ ...given, text: event.target.value })}
        />
      </label>
    </fieldset>
  );
}
