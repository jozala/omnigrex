import type { TimelineEntry, WorkItem } from '../api/client.ts';
import { keysOf } from './keys.ts';

/**
 * One run of a Stage: its start, its end, and in `said` the outcomes and the outputs that it declared.
 */
export type Run = {
  id: string;
  stage: string;
  started?: string;
  ended?: string;
  said: TimelineEntry[];
};

/** What stands in the timeline: a run of a Stage, or any other entry. */
export type Item = { id: string; run: Run } | { id: string; entry: TimelineEntry };

/** The items of a Workflow Attempt, or those from before the first one, which have no `started`. */
export type AttemptItems = { id: string; started?: TimelineEntry; items: Item[] };

/**
 * The entries of a timeline by Attempt. The entries of one run of a Stage are one item, where the run started, and what
 * was said during it follows.
 */
export function attemptsOf(entries: TimelineEntry[]): AttemptItems[] {
  const ids = keysOf(entries);
  let attempt: AttemptItems = { id: '', items: [] };
  const attempts = [attempt];
  // The latest run of each Stage in the Attempt.
  let runs = new Map<string, Run>();
  let report: string | undefined;
  function begin(id: string, stage: string, started?: string): Run {
    const run: Run = { id, stage, started, said: [] };
    runs.set(stage, run);
    attempt.items.push({ id, run });
    return run;
  }

  for (const [index, entry] of entries.entries()) {
    const id = ids[index] ?? '';
    const { kind, at, stage = '' } = entry;
    const run = runs.get(stage);
    switch (kind) {
      case 'attempt_started': {
        const [before, causes] = withoutCauses(attempt.items, at);
        attempt.items = before;
        attempt = { id, started: entry, items: causes };
        attempts.push(attempt);
        runs = new Map();
        break;
      }
      case 'stage_started':
        begin(id, stage, at);
        break;
      case 'stage_ended':
        (run ?? begin(id, stage)).ended = at;
        break;
      case 'outcome': {
        // Omnigrex did not always record the starts, so another outcome can be that of another run.
        const over = run && (!run.started || run.ended) && declarationOf(run);
        const declaring = run && !over ? run : begin(id, stage);
        declaring.said.push(entry);
        report = entry.text;
        break;
      }
      case 'stage_output':
        (run ?? begin(id, stage)).said.push(entry);
        break;
      case 'human_handoff': {
        const reported = repeats(entry.text, report);
        attempt.items.push({ id, entry: reported ? { ...entry, text: undefined } : entry });
        break;
      }
      default:
        attempt.items.push({ id, entry });
    }
  }
  return attempts.filter(({ started, items }) => started || items.length > 0);
}

/**
 * The items without what a person did or wrote to start the next Attempt at the time at, and those. Omnigrex gives them
 * the time of the start, but may tell the end of the Attempt before after them.
 */
function withoutCauses(items: Item[], at: string): [Item[], Item[]] {
  const isCause = (item: Item) =>
    'entry' in item &&
    item.entry.at === at &&
    ['human_action', 'message', 'review'].includes(item.entry.kind) &&
    ['user', 'code_host_user'].includes(item.entry.author?.kind ?? '');
  return [items.filter((item) => !isCause(item)), items.filter(isCause)];
}

/** Whether the text of a Human Handoff only repeats report, the one of the outcome before it, of which Omnigrex may have cut the end. */
export function repeats(text?: string, report?: string): boolean {
  if (!text || !report) {
    return false;
  }
  const begin = text.indexOf(report.slice(0, 200));
  return text.endsWith(report) || (begin >= 0 && text.endsWith('...') && report.startsWith(text.slice(begin, -3)));
}

/** The last actual declaration, also when its result is hidden. Used for historical run boundaries. */
const declarationOf = ({ said }: Run): TimelineEntry | undefined => said.findLast(({ kind }) => kind === 'outcome');

/** The selected declaration supplies both result text and kind. An ended input yield has no result. */
export function resultOf(run: Run): TimelineEntry | undefined {
  const declared = declarationOf(run);
  return run.ended && declared?.outcome_kind === 'needs_human_input' ? undefined : declared;
}

/** The name of the selected result, for callers that only need text. */
export const outcomeOf = (run: Run): string | undefined => resultOf(run)?.outcome;

/** What a run reported last, which is the text of its outcome, or else of an output. */
export function reportOf(said: Run['said']): string | undefined {
  const texts = said.filter(({ text }) => text);
  return (texts.findLast(({ kind }) => kind === 'outcome') ?? texts.at(-1))?.text;
}

export const runsOf = (attempts: AttemptItems[]): Run[] =>
  attempts.flatMap(({ items }) => items.flatMap((item) => ('run' in item ? [item.run] : [])));

/** Whether a Stage of the Work Item goes on or waits. After the merge no agent goes on with an answer. */
export const isActive = ({ state, merged }: Pick<WorkItem, 'state' | 'merged'>): boolean =>
  state === 'running' || (state === 'waiting_for_input' && !merged);

/** The run that goes on or waits, if the Work Item has one. */
export function currentOf(runs: Run[], workItem: Pick<WorkItem, 'state' | 'merged'>): Run | undefined {
  const last = runs.at(-1);
  return isActive(workItem) && last?.started && !last.ended ? last : undefined;
}

/** The ID of what the last entry is in: a run stands where it started, so others can stand after the one that ended last. */
export function latestOf(entries: TimelineEntry[], attempts: AttemptItems[]): string | undefined {
  const last = entries.at(-1);
  return last && ['stage_started', 'outcome', 'stage_output', 'stage_ended'].includes(last.kind)
    ? runsOf(attempts).findLast(({ stage }) => stage === last.stage)?.id
    : keysOf(entries).at(-1);
}

/** The question round that a Work Item waits with, if one is open, or else whether somebody answered the latest one. */
export function roundOf(timeline: TimelineEntry[]): { open?: TimelineEntry; answered: boolean } {
  const latest = timeline.findLast(({ kind }) => kind === 'question_round');
  const open = timeline.find(({ open }) => open);
  return {
    open,
    answered:
      !open && !!latest && timeline.some(({ kind, target }) => kind === 'answer' && target === latest.reference),
  };
}
