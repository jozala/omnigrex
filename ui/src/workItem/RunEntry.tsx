import { type ReactNode, useEffect, useState } from 'react';
import type { TimelineEntry } from '../api/client';
import { Disclosure } from '../components/Disclosure';
import { textLink } from '../components/links';
import { Mark } from '../components/OutcomeMark';
import { Markdown, Words } from '../Markdown';
import { At } from './At';
import { By } from './ConversationEntry';
import { EntryLine, entryLook } from './Entry';
import type { Progress } from './progress';
import { type Run, reportOf } from './runs';

/**
 * One run of a Stage, with how it went and how long it took. What it reported stands there shortened, and as a whole also
 * when the address names the run.
 */
export function RunEntry({ run, progress }: { run: Run; progress: Progress }) {
  const { id, started, ended, said } = run;
  const [open, setOpen] = useNamed(id);
  const at = ended ?? (progress.current ? started : (said.at(-1)?.at ?? started));
  const plans = said.filter(({ plan_revision }) => plan_revision);
  return (
    <article id={id} className={entryLook}>
      <RunReport run={run} progress={progress} beside={at && <At time={at} />} open={open} onOpen={setOpen} />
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

type ReportProps = {
  run: Run;
  progress: Progress;
  beside: ReactNode;
  /** Whether it stands on its own, and not in the box of the timeline. */
  bare?: boolean;
  open: boolean;
  onOpen: (open: boolean) => void;
};

/** How a run went, with the first two lines of its last report, and all that it reported once a person opens it (RD-4). */
export function RunReport({ run: { stage, said }, progress, beside, bare = false, open, onOpen }: ReportProps) {
  const { look, words, duration } = progress;
  const line = (
    <EntryLine beside={beside}>
      <span className="flex min-w-0 flex-wrap gap-x-2.5">
        <strong className="min-w-0 font-semibold wrap-anywhere">{stage}</strong>{' '}
        {words && <Mark look={look}>{words}</Mark>}{' '}
        {duration && <span className="text-muted-foreground">{duration}</span>}
      </span>
    </EntryLine>
  );
  const texts = said.filter(({ text }) => text);
  const report = reportOf(said);
  return report ? (
    <Disclosure name={line} preview={<Words text={report} />} bare={bare} open={open} onOpen={onOpen}>
      {texts.map((entry, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: what was said stays in its order.
        <Said key={index} entry={entry} />
      ))}
    </Disclosure>
  ) : (
    // It has nothing to open, and stands in line with the ones that do.
    <div className={bare ? undefined : 'py-3 pr-4 pl-10'}>{line}</div>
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
