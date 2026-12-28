import type { Question } from '../api/client';
import { Markdown } from '../Markdown';

export function Questions({ questions }: { questions: Question[] }) {
  return (
    <ol className="m-0 grid list-decimal gap-3 pl-6">
      {questions.map(({ id, text, options, recommended }) => (
        <li key={id}>
          <Markdown text={text} />
          {options && (
            <ul className="m-0 list-disc pl-6">
              {options.map((option) => (
                <li key={option.id}>
                  {option.label}
                  {option.id === recommended && <span className="text-muted-foreground"> (recommended)</span>}
                </li>
              ))}
            </ul>
          )}
        </li>
      ))}
    </ol>
  );
}
