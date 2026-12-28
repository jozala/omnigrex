import { Circle, CircleCheck } from 'lucide-react';
import { useId, useState } from 'react';
import type { Question } from '../api/client';
import { Dialog } from '../components/Dialog';
import { TextField } from '../components/TextField';
import { Button } from '../components/ui/button';
import { Markdown, Words } from '../Markdown';
import type { Place } from './useActing';
import { type Answering, answersOf, type Given } from './useAnswers';

type Props = {
  round: string;
  questions: Question[];
  answering: Answering;
  place: Place;
};

/** Answers a question round with one submission (UI-Q9), and asks before it leaves a question out (UI-Q39). */
export function AnswerForm({ round, questions, answering, place }: Props) {
  const [asking, setAsking] = useState(false);
  const [sentNothing, setSentNothing] = useState(false);
  const { given, taken } = answering.roundOf(round);
  const answers = answersOf(questions, { given });
  const unanswered = questions.filter(({ id }) => !answers.some(({ question }) => question === id));

  function send() {
    setAsking(false);
    answering.send(round, answers, place);
  }

  return (
    <>
      <form
        className="grid min-w-0 gap-4"
        onSubmit={(event) => {
          event.preventDefault();
          setSentNothing(answers.length === 0);
          if (answers.length > 0 && unanswered.length > 0) {
            setAsking(true);
          } else if (answers.length > 0) {
            send();
          }
        }}
      >
        {questions.map((question) => (
          <Asked
            key={question.id}
            name={`${round} ${question.id}`}
            question={question}
            given={given[question.id] ?? {}}
            onChange={(next) => answering.give(round, question.id, next)}
          />
        ))}
        <Button
          type="submit"
          variant={place === 'main' ? 'primary' : 'outline'}
          className="justify-self-start"
          disabled={given === taken}
        >
          Send answers
        </Button>
        {sentNothing && answers.length === 0 && (
          <p role="alert" className="text-destructive">
            Answer at least one question.
          </p>
        )}
      </form>
      <Dialog
        title={`${unanswered.length} of ${questions.length} questions ${unanswered.length === 1 ? 'is' : 'are'} unanswered`}
        open={asking}
        onClose={() => setAsking(false)}
      >
        <ul className="list-disc pl-6">
          {unanswered.map(({ id, text }) => (
            <li key={id}>
              <Words text={text} />
            </li>
          ))}
        </ul>
        <p>The agent goes on without an answer to them. It is told that they are open, and may ask again.</p>
        <div className="flex flex-wrap justify-end gap-2">
          <Button onClick={() => setAsking(false)}>Back</Button>
          <Button onClick={send}>Send anyway</Button>
        </div>
      </Dialog>
    </>
  );
}

type AskedProps = { name: string; question: Question; given: Given; onChange: (given: Given) => void };

function Asked({ name, question, given, onChange }: AskedProps) {
  const asked = useId();
  return (
    <fieldset
      aria-labelledby={asked}
      className="grid min-w-0 gap-2.5 border-attention-border/60 not-first:border-t not-first:pt-4"
    >
      <div id={asked} className="font-medium">
        <Markdown text={question.text} />
      </div>
      {question.options?.map(({ id, label }) => {
        const chosen = given.option === id;
        const Icon = chosen ? CircleCheck : Circle;
        return (
          <Button
            key={id}
            aria-pressed={chosen}
            className="justify-start gap-2.5 py-2.5 text-start text-base aria-pressed:border-primary aria-pressed:bg-accent md:text-sm"
            // A second click takes the choice back, for an answer in words alone.
            onClick={() => onChange({ ...given, option: chosen ? undefined : id })}
          >
            <Icon className={chosen ? 'text-primary' : 'text-muted-foreground'} />
            <span className="min-w-0">
              {label}
              {id === question.recommended && <span className="text-success"> Recommended</span>}
            </span>
          </Button>
        );
      })}
      <TextField
        name={name}
        label={question.options ? 'More about your choice, or another answer' : 'Your answer'}
        rows={2}
        value={given.text ?? ''}
        onChange={(text) => onChange({ ...given, text })}
      />
    </fieldset>
  );
}
