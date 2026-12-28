import { useEffect, useState } from 'react';
import type { TimelineEntry } from '../api/client';
import { Disclosure } from '../components/Disclosure';
import { textLink } from '../components/links';
import { Mark } from '../components/OutcomeMark';
import { Markdown, Words } from '../Markdown';
import { At } from './At';
import { By } from './ConversationEntry';
import { EntryLine, entryLook } from './Entry';
import type { Progress } from './progress';
import type { Run } from './runs';

/**
 * One run of a Stage, with how it went and how long it took. What it reported last stands there with its first two lines,
 * and all that it reported once a person opens it (RD-4), or when the address names it.
 */
export function RunEntry({ run, progress }: { run: Run; progress: Progress }) {
  const { id, stage, started, ended, said } = run;
  const { look, words, duration, current } = progress;
  const [open, setOpen] = useNamed(id);
  const at = ended ?? (current ? started : (said.at(-1)?.at ?? started));
  const line = (
    <EntryLine beside={at && <At time={at} />}>
      <span className="flex min-w-0 flex-wrap gap-x-2.5">
        <strong className="min-w-0 font-semibold wrap-anywhere">{stage}</strong>{' '}
        {words && <Mark look={look}>{words}</Mark>}{' '}
        {duration && <span className="text-muted-foreground">{duration}</span>}
      </span>
    </EntryLine>
  );
  const texts = said.filter(({ text }) => text);
  const report = texts.findLast(({ kind }) => kind === 'outcome') ?? texts.at(-1);
  const plans = said.filter(({ plan_revision }) => plan_revision);
  return (
    <article id={id} className={entryLook}>
      {report?.text ? (
        <Disclosure name={line} preview={<Words text={report.text} />} open={open} onOpen={setOpen}>
          {texts.map((entry, index) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: what was said stays in its order.
            <Said key={index} entry={entry} />
          ))}
        </Disclosure>
      ) : (
        // It has nothing to open, and stands in line with the ones that do.
        <div className="py-3 pr-4 pl-10">{line}</div>
      )}
      {plans.map(({ author, plan_revision }) => (
        <p key={plan_revision} className="pr-4 pb-3 pl-10">
          {author && <By author={author} />} wrote{' '}
          <a href={`?plan=${plan_revision}`} className={textLink}>
            plan {plan_revision}
          </a>
        </p>
      ))}
    </article>
  );
}

/** What a run declared: an outcome with its report, or an output. */
function Said({ entry: { kind, at, author, outcome, text = '' } }: { entry: TimelineEntry }) {
  return (
    <div className="grid min-w-0 gap-1.5">
      <p className="text-sm text-muted-foreground">
        {author && <By author={author} />} {kind === 'outcome' ? `declared ${outcome}` : 'wrote the output'},{' '}
        <At time={at} />
      </p>
      <Markdown text={text} />
    </div>
  );
}

/** Whether the entry with this ID is open, which it also is once the address or a link that a person clicks names it. */
function useNamed(id: string): [boolean, (open: boolean) => void] {
  const [open, setOpen] = useState(() => window.location.hash === `#${id}`);
  useEffect(() => {
    const look = ({ type, target }: Event) => {
      // A click on a link to the address that the page already has changes no address.
      const link = type === 'click' ? target instanceof Element && target.closest('a') : window.location;
      if (link && link.hash === `#${id}`) {
        setOpen(true);
      }
    };
    window.addEventListener('hashchange', look);
    window.addEventListener('click', look);
    return () => {
      window.removeEventListener('hashchange', look);
      window.removeEventListener('click', look);
    };
  }, [id]);
  return [open, setOpen];
}
