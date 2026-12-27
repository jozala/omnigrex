import type { DiffSide, InlineComment } from '../api/client.ts';

/** The lines are those of the new file unless this says otherwise. */
const sides: Record<DiffSide, string> = { before: ' before the change', after: '' };

/** The lines that a comment is about, such as `lines 12-17`. */
export function linesOf({ start_line, line, start_side, side }: InlineComment): string {
  if (line === undefined) {
    return 'the whole file';
  }
  if (start_line === undefined || (start_line === line && (start_side ?? side) === side)) {
    return `line ${line}${sides[side]}`;
  }
  if (start_side !== undefined && start_side !== side) {
    return `line ${start_line} ${start_side} the change to line ${line} ${side} it`;
  }
  return `lines ${start_line}-${line}${sides[side]}`;
}
