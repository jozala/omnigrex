import type { Question } from '../api/client';
import { Markdown } from '../Markdown';

export function Questions({ questions }: { questions: Question[] }) {
  return (
    <ol className="questions">
      {questions.map(({ id, text, options, recommended }) => (
        <li key={id}>
          <Markdown text={text} />
          {options && (
            <ul>
              {options.map((option) => (
                <li key={option.id}>
                  {option.label}
                  {option.id === recommended && <span className="meaning"> (recommended)</span>}
                </li>
              ))}
            </ul>
          )}
        </li>
      ))}
    </ol>
  );
}
