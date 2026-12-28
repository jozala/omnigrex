import {
  Ban,
  CircleCheck,
  CircleDashed,
  CirclePause,
  CircleQuestionMark,
  LoaderCircle,
  Moon,
  TriangleAlert,
} from 'lucide-react';
import type { WorkItem, WorkItemState } from '../api/client';
import { needsNoAnswer } from '../facts';
import { states } from '../overview/filters';
import { type Look, Mark, neutral } from './OutcomeMark';

const attention = 'text-attention';
const quiet = 'text-muted-foreground';

export const looks: Record<WorkItemState, Look> = {
  running: { icon: LoaderCircle, colour: 'text-primary' },
  waiting_for_input: { icon: CircleQuestionMark, colour: attention },
  idle: { icon: CirclePause, colour: attention },
  human_handoff: { icon: TriangleAlert, colour: attention },
  completed: { icon: CircleCheck, colour: 'text-success' },
  cancelled: { icon: Ban, colour: quiet },
  closed: { icon: CircleCheck, colour: quiet },
  dormant: { icon: Moon, colour: quiet },
  not_started: { icon: CircleDashed, colour: quiet },
};

/** The state of a Work Item. */
export function StateMark({ of }: { of: Pick<WorkItem, 'state' | 'merged'> }) {
  return needsNoAnswer(of) ? (
    <Mark look={neutral}>No answer needed</Mark>
  ) : (
    <Mark look={looks[of.state]}>{states[of.state].label}</Mark>
  );
}
