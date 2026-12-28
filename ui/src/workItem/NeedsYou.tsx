import { type ReactNode, useId, useState } from 'react';
import { doAgain } from '../again';
import type { Action, ActionList, WorkItemPage } from '../api/client';
import { cn } from '../components/cn';
import { ExternalLink } from '../components/ExternalLink';
import { textLink } from '../components/links';
import { Button, buttonVariants } from '../components/ui/button';
import { Markdown } from '../Markdown';
import { LoadingFailed } from '../Notice';
import { type Loaded, latest } from '../useLoaded';
import { ActionForm } from './ActionForm';
import { AnswerForm } from './AnswerForm';
import { By } from './ConversationEntry';
import { onceMergedAdvice } from './Facts';
import { handoffOf, type Need } from './needs';
import { progressOf } from './progress';
import { Reason } from './Reason';
import { GiveReview } from './ReviewDialog';
import { RunReport } from './RunEntry';
import { type Run, repeats, reportOf, roundOf } from './runs';
import { type Acting, idOf } from './useActing';
import type { Answering } from './useAnswers';
import type { Reviewing } from './useReview';

type Props = {
  page: WorkItemPage;
  runs: Run[];
  actions: Loaded<ActionList>;
  acting: Acting;
  answering: Answering;
  review: Reviewing;
  /** Reads the page again. */
  readAgain: () => void;
};

/** The one place that asks a person to act, with all that they need for it (RD-7). Its heading says what to do. */
export function NeedsYou({ need, ...props }: Props & { need: Need }) {
  switch (need) {
    case 'answer':
      return <Answer {...props} />;
    case 'resume':
      return <Resume {...props} />;
    case 'choose':
      return <Choose {...props} />;
    case 'merge':
      return <Merge {...props} />;
    case 'close':
      return <Close {...props} />;
  }
}

/** The actions that the panel has, which are not in the side column. */
export function actionsFor(need: Need | undefined, acting: Acting): Action[] {
  const asked = acting.offered.filter((action) => asksFor(need, action));
  if (acting.old) {
    // Only what the person uses stays until it is known again.
    return asked.filter((action) => acting.draftOf(action).open || acting.draftOf(action).text !== '');
  }
  const possible = asked.filter(({ admissible }) => admissible);
  // When none is possible, the panel tells why.
  return need === 'close' || (need === 'choose' && possible.length > 0) ? possible : asked;
}

/** Whether action is one of those that the panel has for need. */
export const asksFor = (need: Need | undefined, { kind }: Action): boolean =>
  (need === 'resume' && kind === 'resume') ||
  (need === 'choose' && kind === 'declared') ||
  (need === 'close' && kind === 'close');

/** Whether the panel offers a Review, since it is the only thing that moves the work on, or nobody can tell whether it is. */
export const reviewMovesOn = (need: Need | undefined, acting: Acting, review: Reviewing): boolean =>
  need === 'choose' &&
  (review.starts || review.unknown) &&
  !actionsFor(need, acting).some(({ admissible }) => admissible);

function Panel({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section
      id="actions"
      tabIndex={-1}
      aria-labelledby="needs-you"
      className="grid min-w-0 gap-4 rounded-lg border border-attention-border bg-attention-surface p-4 md:p-5"
    >
      <h2 id="needs-you" className="text-base font-semibold wrap-anywhere">
        {title}
      </h2>
      {children}
    </section>
  );
}

function Answer({ page: { timeline }, answering }: Props) {
  const { open: round } = roundOf(timeline);
  return (
    <Panel title={round?.author ? `Answer the ${round.author.name}` : 'Answer the question'}>
      {round?.text && <Markdown text={round.text} />}
      {round?.reference && (
        <AnswerForm
          key={round.reference}
          round={round.reference}
          questions={round.questions ?? []}
          answering={answering}
          place="main"
        />
      )}
    </Panel>
  );
}

function Resume(props: Props) {
  const handoff = handoffOf(props.page);
  // Omnigrex cuts the text of a Human Handoff, and says before it what the agent declared.
  const report = props.runs.findLast(({ said }) => said.some(({ kind }) => kind === 'outcome'));
  const reported = report && reportOf(report.said);
  const text = repeats(handoff?.text, reported) ? reported : handoff?.text;
  return (
    <Panel title="Resume the work">
      {handoff?.cause && <p className="wrap-anywhere">{handoff.cause}</p>}
      {text && <Markdown text={text} />}
      <ActionsRead {...props} />
      <PanelActions {...props} need="resume" />
    </Panel>
  );
}

function Choose(props: Props) {
  const { actions, acting, review } = props;
  const list = latest(actions);
  const declared = actionsFor('choose', acting);
  const known = actions.status === 'loaded' && !list?.unavailable;
  const reviews = reviewMovesOn('choose', acting, review);
  let title = 'No action is possible now';
  if (known && declared.some(({ admissible }) => admissible)) {
    title = 'Choose how to go on';
  } else if (!known || (declared.length === 0 && review.unknown)) {
    title = 'What can be done next is not known';
  } else if (declared.length === 0 && !reviews) {
    title = 'Nothing is left to choose';
  }
  return (
    <Panel title={title}>
      <LastRun {...props} />
      <ActionsRead {...props} />
      {list?.unavailable && <Reason text={list.unavailable} />}
      {known && declared.length === 0 && !reviews && (
        <p>
          The Workflow declares no action, and a Review would start nothing. When nothing is left to do, close this Work
          Item.
        </p>
      )}
      <PanelActions {...props} need="choose" />
      {reviews && (
        <>
          {review.starts && <p>A Review of the Change Proposal can still move the work on.</p>}
          <GiveReview review={review} place="main" />
        </>
      )}
    </Panel>
  );
}

function Merge(props: Props) {
  const { page, review } = props;
  const { change_proposal: proposal, ci_outcome: ci } = page.work_item;
  const id = useId();
  const name = proposal?.name ?? 'the Change Proposal';
  return (
    <Panel title={`Merge ${name}`}>
      <LastRun {...props} />
      <p>
        {ci && `The last CI ${{ passed: 'passed', failed: 'failed', timed_out: 'timed out' }[ci]}. `}A person merges{' '}
        {name} on the Code Host.{' '}
        {page.after_merge === 'closes' ? 'Omnigrex then closes the Work Item.' : 'The Work Item then stays open.'}
      </p>
      <div className="flex flex-wrap items-center gap-2">
        {proposal && (
          <ExternalLink href={proposal.url} className={buttonVariants({})}>
            Open {name}
          </ExternalLink>
        )}
        <Button
          disabled={!!review.hindered}
          aria-describedby={review.hindered && id}
          onClick={() => review.show('main', 'changes_requested')}
        >
          Ask for changes
        </Button>
      </div>
      {review.hindered && <Reason id={id} text={review.hindered} />}
    </Panel>
  );
}

function Close(props: Props) {
  return (
    <Panel title="Close the Work Item">
      <p>{onceMergedAdvice(props.page.work_item.state)}</p>
      <PanelActions {...props} need="close" />
    </Panel>
  );
}

/** The run of a Stage that ended last, with who did it and what they reported. */
function LastRun({ page: { work_item: workItem, timeline }, runs }: Props) {
  const [open, setOpen] = useState(false);
  const run = runs.at(-1);
  if (!run) {
    return null;
  }
  const agent = run.said.findLast(({ author }) => author?.kind === 'agent')?.author;
  const plan = run.said.findLast(({ plan_revision }) => plan_revision)?.plan_revision;
  return (
    <div className={cn('-mt-2 grid min-w-0 justify-items-start gap-1', !plan && '-mb-2')}>
      <RunReport
        run={run}
        progress={progressOf(workItem, timeline, runs)(run)}
        beside={agent && <By author={agent} />}
        bare
        open={open}
        onOpen={setOpen}
      />
      {plan && (
        <a href={`?plan=${plan}`} className={textLink}>
          Read the plan
        </a>
      )}
    </div>
  );
}

/** That the actions are not there yet, or why they could not be read. */
export function ActionsRead({ actions, readAgain }: Pick<Props, 'actions' | 'readAgain'>) {
  switch (actions.status) {
    case 'loading':
      return <p role="status">Loading what you can do…</p>;
    case 'failed':
      return <LoadingFailed title="What you can do now is not known" reason={actions.reason} again={readAgain} />;
    default:
      return null;
  }
}

function PanelActions({ page: { work_item: workItem }, acting, need }: Props & { need: Need }) {
  const shown = actionsFor(need, acting);
  return (
    <>
      {shown.map((action) => (
        <ActionForm key={idOf(action)} action={action} acting={acting} workItem={workItem} place="main" />
      ))}
      {shown.some(({ note }) => note) && <p className="text-sm text-muted-foreground">{doAgain(workItem.merged)}</p>}
    </>
  );
}
