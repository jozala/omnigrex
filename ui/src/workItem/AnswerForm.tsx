import { useId, useRef, useState } from 'react';
import { type Answer, api, type Question } from '../api/client';
import { Decided } from '../Decided';
import { Markdown, Words } from '../Markdown';
import { useWrites } from '../writes';
import { Questions } from './Questions';

type Props = {
  workItem: string;
  round: string;
  questions: Question[];
  /** Whether the round waits for an answer now. */
  open: boolean;
  /** Called when Omnigrex decided about the answers, also to refuse them. */
  onSent: () => void;
};

type Given = Omit<Answer, 'question'>;

/**
 * The questions of a round. While it is open, one submission answers it (UI-Q9), and the form asks before it leaves one
 * out (UI-Q39). Answers that Omnigrex did not take stay when the round is not open any more.
 */
export function AnswerForm({ workItem, round, questions, open, onSent }: Props) {
  const [given, setGiven] = useState<Record<string, Given>>({});
  const [taken, setTaken] = useState<typeof given>();
  const [sent, setSent] = useState<string>();
  const [sentNothing, setSentNothing] = useState(false);
  const confirmation = useRef<HTMLDialogElement>(null);
  const confirmed = useId();
  const { sending, decision, submit } = useWrites();

  const answers = questions.flatMap(({ id }) => answerOf(id, given[id]));
  const unanswered = questions.filter(({ id }) => !answers.some(({ question }) => question === id));
  const untaken = answers.length > 0 && given !== taken;
  // While no answer came, or none at all, nobody knows.
  const undecided = JSON.stringify(answers) === sent && (sending || decision?.status === 'failed');

  function begin() {
    setSentNothing(answers.length === 0);
    if (answers.length > 0 && unanswered.length > 0) {
      confirmation.current?.showModal();
    } else if (answers.length > 0) {
      send();
    }
  }

  async function send() {
    confirmation.current?.close();
    setSent(JSON.stringify(answers));
    const decided = await submit(answers, (key) =>
      api.POST('/api/work-items/{reference}/answers', {
        params: { path: { reference: workItem }, header: { 'Idempotency-Key': key } },
        body: { target: round, answers },
      }),
    );
    if (decided?.status === 'accepted') {
      setTaken(given);
    }
    if (decided && decided.status !== 'failed') {
      onSent();
    }
  }

  return (
    <>
      {open || untaken ? (
        <form className="writing" onSubmit={(event) => event.preventDefault()}>
          {!open && (
            <p className="meaning">
              This round does not wait for an answer any more.{' '}
              {undecided
                ? 'Omnigrex did not say whether it took this from you:'
                : 'Omnigrex did not take this from you:'}
            </p>
          )}
          {questions.map((question) => (
            <Answering
              key={question.id}
              question={question}
              given={given[question.id] ?? {}}
              onChange={(next) => setGiven((before) => ({ ...before, [question.id]: next }))}
            />
          ))}
          <div className="buttons">
            <button type="button" disabled={given === taken} onClick={begin}>
              Send answers
            </button>
          </div>
          {sentNothing && answers.length === 0 && (
            <p role="alert" className="decision reason alert">
              Answer at least one question.
            </p>
          )}
        </form>
      ) : (
        <Questions questions={questions} />
      )}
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
    </>
  );
}

/** The answer to a question, if there is one. Blanks are none. */
function answerOf(question: string, { option, text = '' }: Given = {}): Answer[] {
  const written = text.trim() !== '';
  return option || written ? [{ question, ...(option && { option }), ...(written && { text }) }] : [];
}

function Answering(props: { question: Question; given: Given; onChange: (given: Given) => void }) {
  const { question, given, onChange } = props;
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
          onChange={(event) => onChange({ ...given, text: event.target.value })}
        />
      </label>
    </fieldset>
  );
}
