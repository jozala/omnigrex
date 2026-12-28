import { useState } from 'react';
import { type Answer, api, type Question } from '../api/client';
import { useWrites } from '../writes';
import type { Place } from './useActing';

export type Given = Omit<Answer, 'question'>;

/**
 * What a person answers to a question round. `taken` is what Omnigrex took of it, and `unknown` are the answers of which
 * nobody knows whether it took them, since they are on their way or no answer came.
 */
export type Round = { given: Record<string, Given>; taken?: Record<string, Given>; unknown?: string };

const untouched: Round = { given: {} };

/** The answers to the questions that a person gave something for. */
export const answersOf = (questions: Question[], { given }: Round): Answer[] =>
  questions.flatMap(({ id }) => answerOf(id, given[id]));

/** The answer to a question, if there is one. Blanks are none. */
function answerOf(question: string, { option, text = '' }: Given = {}): Answer[] {
  const written = text.trim() !== '';
  return option || written ? [{ question, ...(option && { option }), ...(written && { text }) }] : [];
}

export type Answering = ReturnType<typeof useAnswers>;

/**
 * What a person answers to the question rounds of a Work Item. A round leaves the panel when it does not wait any more, and
 * another one can come, so the answers to each are here.
 */
export function useAnswers(workItem: string, onSent: () => void) {
  const { sending, decision, submit } = useWrites();
  const [place, setPlace] = useState<Place>('main');
  const [rounds, setRounds] = useState<Record<string, Round>>({});
  const roundOf = (reference: string) => rounds[reference] ?? untouched;
  const change = (reference: string, changed: (round: Round) => Partial<Round>) =>
    setRounds((before) => {
      const round = before[reference] ?? untouched;
      return { ...before, [reference]: { ...round, ...changed(round) } };
    });

  async function send(reference: string, answers: Answer[], from: Place) {
    if (sending) {
      return;
    }
    const { given } = roundOf(reference);
    setPlace(from);
    change(reference, () => ({ unknown: JSON.stringify(answers) }));
    const decided = await submit(
      answers,
      (key) =>
        api.POST('/api/work-items/{reference}/answers', {
          params: { path: { reference: workItem }, header: { 'Idempotency-Key': key } },
          body: { target: reference, answers },
        }),
      reference,
    );
    if (decided && decided.status !== 'failed') {
      change(reference, () => ({ unknown: undefined, ...(decided.status === 'accepted' && { taken: given }) }));
      onSent();
    }
  }

  return {
    sending,
    decision,
    place,
    roundOf,
    give: (reference: string, question: string, given: Given) =>
      change(reference, (round) => ({ given: { ...round.given, [question]: given } })),
    send,
  };
}
