import { Bot, CircleQuestionMark, Info, type LucideIcon, TriangleAlert, User } from 'lucide-react';
import type { ReactNode } from 'react';
import type { Author, Question, TimelineEntry } from '../api/client';
import { ExternalLink } from '../components/ExternalLink';
import { aloneLink, textLink } from '../components/links';
import { Markdown } from '../Markdown';
import { Answers } from './Answers';
import { At } from './At';
import { Entry, EntryLine } from './Entry';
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

/** The name of an author, with what tells them from others. */
export function By({ author: { name, kind } }: { author: Author }) {
  return (
    <>
      <strong className="font-semibold">{name}</strong>
      {authorKinds[kind] && <span className="text-muted-foreground"> {authorKinds[kind]}</span>}
    </>
  );
}

/** The icon of an entry and its colour: only what waits for a person, and what people did, has one. */
function iconOf({ kind, open, author }: TimelineEntry): [LucideIcon, string?] {
  if (kind === 'human_handoff') {
    return [TriangleAlert, 'text-attention'];
  }
  if (kind === 'question_round') {
    return [CircleQuestionMark, open ? 'text-attention' : undefined];
  }
  switch (author?.kind) {
    case 'user':
    case 'code_host_user':
      return [User, 'text-primary'];
    case 'omnigrex':
      return [Info];
    default:
      return [Bot];
  }
}

type Props = {
  id: string;
  entry: TimelineEntry;
  /** The questions that an answer is about. */
  asked: Question[];
  /** What a person can write to the entry. For a round it shows the questions, too. */
  writing?: ReactNode;
};

/** What a person, an agent, or Omnigrex said. */
export function ConversationEntry({ id, entry, asked, writing }: Props) {
  const [icon, colour] = iconOf(entry);
  return (
    <Entry id={id} icon={icon} colour={colour}>
      <EntryLine
        beside={
          <>
            {entry.edited && <span>Edited</span>}
            {entry.url && (
              <ExternalLink href={entry.url} className={aloneLink}>
                Original
              </ExternalLink>
            )}
            <At time={entry.at} />
          </>
        }
      >
        <p className="min-w-0">
          {entry.kind === 'human_handoff' ? (
            <strong className="font-semibold">Human Handoff</strong>
          ) : (
            <>
              {entry.author && <By author={entry.author} />} {did(entry)}
            </>
          )}
        </p>
      </EntryLine>
      {entry.deleted && <p className="text-muted-foreground">This was deleted on the Code Host.</p>}
      {entry.cause && <p className="text-muted-foreground">{entry.cause}</p>}
      {entry.text && <Markdown text={entry.text} />}
      {entry.questions && !writing && <Questions questions={entry.questions} />}
      {entry.answers && <Answers answers={entry.answers} asked={asked} />}
      {entry.review && <ReviewDetails review={entry.review} />}
      {writing}
    </Entry>
  );
}

/** What the author did, after the name. A message and a human action tell that themselves. */
function did(entry: TimelineEntry): ReactNode {
  const target = (
    <a href={`#${entry.target}`} className={textLink}>
      {entry.target}
    </a>
  );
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
    case 'refusal':
      return 'refused';
    case 'review':
      return entry.review && `reviewed: ${verdicts[entry.review.verdict]}`;
    default:
      return null;
  }
}
