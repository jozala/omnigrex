import { useId } from 'react';
import { doAgain } from '../again';
import type { ActionList, WorkItemPage } from '../api/client';
import { cn } from '../components/cn';
import { type Loaded, latest } from '../useLoaded';
import { ActionForm } from './ActionForm';
import { AnswerForm } from './AnswerForm';
import { actionsFor, reviewMovesOn } from './NeedsYou';
import { handoffOf, type Need } from './needs';
import { ActionsRead, ReadAgain } from './ReadAgain';
import { Reason } from './Reason';
import { GiveReview } from './ReviewDialog';
import { roundOf } from './runs';
import { type Acting, idOf } from './useActing';
import { type Answering, answersOf } from './useAnswers';
import type { Reviewing } from './useReview';

type Props = {
  page: WorkItemPage;
  /** What the panel asks for, which leaves the rest to the side column. */
  need?: Need;
  actions: Loaded<ActionList>;
  acting: Acting;
  review: Reviewing;
  /** Reads the page again. */
  readAgain: () => void;
};

/**
 * What a person can do besides what the panel asks for, or all of it while nothing needs them (RD-14): the actions that the
 * Workflow declares, with why one is not possible now (UI-Q12), a resume, a Review, and closing or reopening.
 */
export function SideActions({ page, need, actions, acting, review, readAgain }: Props) {
  const mergedId = useId();
  const { work_item: workItem } = page;
  const list = latest(actions);
  const inPanel = actionsFor(need, acting);
  const rest = acting.offered.filter((action) => !inPanel.includes(action));
  // What was so before the Work Item changed says nothing about now.
  const past = acting.old && 'invisible';
  const written = (action: (typeof rest)[number]) => acting.draftOf(action).text !== '';
  const moves = [
    ...rest.filter(
      (action) => action.kind === 'resume' && (action.admissible || handoffOf(page) !== undefined || written(action)),
    ),
    ...rest.filter(({ kind }) => kind === 'declared'),
  ];
  // One list, so that a form in which somebody writes stays the same one when its action goes.
  const shown = [
    ...moves,
    ...acting.gone,
    ...rest.filter(({ kind, admissible }) => (kind === 'close' || kind === 'reopen') && admissible),
  ];
  // The panel tells it where it needs the actions.
  const told = need === 'resume' || need === 'choose' || need === 'close';
  const unavailable = need === 'choose' ? undefined : list?.unavailable;
  // Beside "Ask for changes" the panel says already why no Review can be given.
  const hindered = need === 'merge' && review.hindered && !review.begun;
  const reviews = review.offered && !reviewMovesOn(need, acting, review) && !hindered;
  const unread = !told && actions.status !== 'loaded';
  const nothing = shown.length === 0 && !unavailable && !reviews && !unread;
  if (need && nothing) {
    return null;
  }
  return (
    <section
      id={need ? undefined : 'actions'}
      tabIndex={-1}
      aria-labelledby="side-actions"
      className="grid min-w-0 gap-4 border-t border-border pt-5"
    >
      <ReadAgain reading={!told && acting.reading}>
        <h2 id="side-actions" className="text-base font-semibold">
          Actions
        </h2>
      </ReadAgain>
      {!told && <ActionsRead actions={actions} readAgain={readAgain} />}
      {nothing && <p className="text-sm text-muted-foreground">Nothing can be done now.</p>}
      {/* What several actions share stands once. */}
      {moves.some(({ merged }) => merged) && (
        <p id={mergedId} className={cn('text-sm text-muted-foreground', past)}>
          The Change Proposal was merged, so the disabled actions that give no other reason do not start any more.
        </p>
      )}
      {shown.map((action) => (
        <ActionForm
          key={idOf(action)}
          action={action}
          acting={acting}
          workItem={workItem}
          place="column"
          told={action.merged ? mergedId : undefined}
        />
      ))}
      {moves.some(({ note }) => note) && (
        <p className={cn('text-sm text-muted-foreground', past)}>{doAgain(workItem.merged)}</p>
      )}
      {unavailable && <Reason text={unavailable} className={cn(past)} />}
      {reviews && <GiveReview review={review} place="column" />}
    </section>
  );
}

/** What a person began to answer, and Omnigrex did not take before the round stopped waiting. */
export function LateAnswers({
  page: { timeline },
  need,
  answering,
}: Pick<Props, 'page' | 'need'> & { answering: Answering }) {
  const waiting = need === 'answer' ? roundOf(timeline).open : undefined;
  return timeline.map((entry) => {
    const { kind, reference, questions } = entry;
    if (kind !== 'question_round' || !reference || !questions || entry === waiting) {
      return null;
    }
    const round = answering.roundOf(reference);
    const answers = answersOf(questions, round);
    if (answers.length === 0 || round.given === round.taken) {
      return null;
    }
    const id = `late-${reference}`;
    return (
      <section key={reference} aria-labelledby={id} className="grid min-w-0 gap-3 border-t border-border pt-5">
        <h2 id={id} className="text-base font-semibold">
          Your answers to {reference}
        </h2>
        <p className="text-sm text-muted-foreground">
          This round does not wait for an answer any more.{' '}
          {JSON.stringify(answers) === round.unknown
            ? 'Omnigrex did not say whether it took this from you:'
            : 'Omnigrex did not take this from you:'}
        </p>
        <AnswerForm round={reference} questions={questions} answering={answering} place="column" />
      </section>
    );
  });
}
