import type { Answer, Question } from '../api/client';
import { Markdown, Words } from '../Markdown';

/** The answers to single questions, each below the beginning of its question. */
export function Answers({ answers, asked }: { answers: Answer[]; asked: Question[] }) {
  return (
    <ul className="grid gap-3">
      {answers.map(({ question, option, text }) => {
        const answered = asked.find(({ id }) => id === question);
        const chosen = answered?.options?.find(({ id }) => id === option);
        return (
          <li key={question} className="min-w-0 border-l-2 border-border pl-3">
            <p className="line-clamp-2 text-sm text-muted-foreground wrap-anywhere">
              {answered ? <Words text={answered.text} /> : question}
            </p>
            {option && <p className="font-semibold">{chosen?.label ?? option}</p>}
            {text && <Markdown text={text} />}
          </li>
        );
      })}
    </ul>
  );
}
