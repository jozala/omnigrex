import type { ReactNode } from 'react';
import type { Author, Question, TimelineEntry } from '../api/client';
import { Markdown } from '../Markdown';
import { Answers } from './Answers';
import { At } from './At';
import { Questions } from './Questions';
import { ReviewDetails, verdicts } from './ReviewDetails';

/** What tells an author from a person in Omnigrex, who may have the same name. */
const authorKinds: Record<Author['kind'], string> = {
  user: '',
  code_host_user: 'on the Code Host',
  agent: 'agent',
  omnigrex: '',
  bot: 'bot',
};

/** What a person, an agent, or Omnigrex said. `asked` are the questions that an answer is about. */
export function ConversationEntry(props: { entry: TimelineEntry; author: Author; asked: Question[] }) {
  const { entry, author, asked } = props;
  return (
    <article id={entry.reference} className={`entry ${author.kind} ${entry.kind}`}>
      <header>
        <p>
          <strong>{author.name}</strong>
          {authorKinds[author.kind] && <span className="author-kind"> {authorKinds[author.kind]}</span>} {did(entry)}
        </p>
        <p className="origin">
          {entry.edited && <span>Edited</span>}
          {entry.url && (
            <a href={entry.url} target="_blank" rel="noopener noreferrer">
              Original
            </a>
          )}
          <At time={entry.at} />
        </p>
      </header>
      {entry.deleted && <p className="meaning">This was deleted on the Code Host.</p>}
      {entry.cause && <p>{entry.cause}</p>}
      {entry.text && <Markdown text={entry.text} />}
      {entry.questions && <Questions questions={entry.questions} />}
      {entry.answers && <Answers answers={entry.answers} asked={asked} />}
      {entry.review && <ReviewDetails review={entry.review} />}
    </article>
  );
}

/** What the author did, after the name. A message and a human action tell that themselves. */
function did(entry: TimelineEntry): ReactNode {
  const target = <a href={`#${entry.target}`}>{entry.target}</a>;
  switch (entry.kind) {
    case 'question_round':
      return `asked ${entry.reference}`;
    case 'answer':
      return (
        <>
          answered {target} with {entry.reference}
        </>
      );
    case 'amendment':
      return (
        <>
          amended {target} with {entry.reference}
        </>
      );
    case 'steering':
      return `gave the instruction ${entry.reference}`;
    case 'outcome':
      return `declared the outcome ${entry.outcome} in Stage ${entry.stage}`;
    case 'stage_output':
      return entry.plan_revision ? (
        <>
          wrote <a href={`?plan=${entry.plan_revision}`}>plan {entry.plan_revision}</a>
        </>
      ) : (
        `wrote the output of Stage ${entry.stage}`
      );
    case 'human_handoff':
      return `stopped Attempt ${entry.attempt} with a Human Handoff`;
    case 'refusal':
      return 'refused';
    case 'review':
      return entry.review && `reviewed: ${verdicts[entry.review.verdict]}`;
    default:
      return null;
  }
}
