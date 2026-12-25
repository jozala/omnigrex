import type { Answer, Question } from '../api/client';
import { Markdown, Words } from '../Markdown';

/** The answers to single questions, each below the beginning of its question. */
export function Answers({ answers, asked }: { answers: Answer[]; asked: Question[] }) {
  return (
    <ul className="answers">
      {answers.map(({ question, option, text }) => {
        const answered = asked.find(({ id }) => id === question);
        const chosen = answered?.options?.find(({ id }) => id === option);
        return (
          <li key={question}>
            <p className="asked">{answered ? <Words text={answered.text} /> : question}</p>
            {option && <p className="chosen">{chosen?.label ?? option}</p>}
            {text && <Markdown text={text} />}
          </li>
        );
      })}
    </ul>
  );
}
