import type { ReactNode } from 'react';
import type { Usage } from '../api/client';
import { cn } from '../components/cn';
import { count } from './amounts';
import { Cost } from './Cost';

type Row = {
  key: string;
  /** What used it. */
  name: ReactNode;
  repository?: string;
  usage: Usage;
};

type Props = {
  /** The header of the names. */
  of: string;
  rows: Row[];
  /** Whether the token counts are there. */
  tokens: boolean;
};

/**
 * What each row used, as a list with the cost beside the name, or with the token counts: as a table where there is room
 * for its columns, and else with a card for each row. For a screen reader it is a table in each case.
 */
export function UsageTable({ of, rows, tokens }: Props) {
  const header = 'px-4 py-2.5 font-medium wrap-normal text-muted-foreground';
  const row = cn(
    'border-b border-border px-4 last:border-b-0 md:px-5',
    tokens
      ? 'grid gap-1 py-3.5 @5xl:table-row'
      : 'grid grid-cols-[minmax(0,1fr)_fit-content(50%)] items-center gap-x-6 py-3',
  );
  const table = '@5xl:table-cell @5xl:px-4 @5xl:py-3.5 @5xl:align-top';
  const name = cn('min-w-0 text-start font-semibold', tokens && [table, '@5xl:min-w-56']);
  /** In a card the name of the column stands before its value. */
  const value = tokens
    ? cn(
        'flex justify-between gap-x-4 before:shrink-0 before:font-normal before:text-muted-foreground before:content-[attr(data-label)] @5xl:before:hidden',
        table,
      )
    : 'min-w-0';
  const figure = cn(value, 'text-end tabular-nums');
  const repositories = rows.some(({ repository }) => repository);
  return (
    <div className={cn('@container min-w-0 rounded-lg border border-border bg-card', !tokens && 'max-w-3xl')}>
      <table className={cn('block', tokens && '@5xl:table @5xl:w-full')}>
        <thead className={cn('sr-only', tokens && '@5xl:not-sr-only @5xl:table-header-group')}>
          <tr className="border-b border-border">
            <th scope="col" className={cn(header, 'text-start')}>
              {of}
            </th>
            {repositories && (
              <th scope="col" className={cn(header, 'text-start')}>
                Repository
              </th>
            )}
            <th scope="col" className={cn(header, 'text-end')}>
              Estimated cost
            </th>
            {tokens &&
              kinds.map(({ label }) => (
                <th key={label} scope="col" className={cn(header, 'text-end')}>
                  {label}
                </th>
              ))}
          </tr>
        </thead>
        <tbody className={cn('block', tokens && '@5xl:table-row-group')}>
          {rows.map(({ key, name: called, repository, usage }) => (
            <tr key={key} className={row}>
              <th scope="row" className={name}>
                {called}
              </th>
              {repositories && (
                <td data-label="Repository" className={cn(value, tokens ? '@5xl:min-w-40' : 'text-muted-foreground')}>
                  <span className="min-w-0 text-end @5xl:text-start">{repository}</span>
                </td>
              )}
              <td
                data-label="Estimated cost"
                className={cn(figure, 'font-semibold', !tokens && 'col-start-2 row-span-2 row-start-1')}
              >
                <span className="min-w-0">
                  <Cost usage={usage} />
                </span>
              </td>
              {tokens &&
                kinds.map(({ label, of }) => (
                  <td key={label} data-label={label} className={cn(figure, 'whitespace-nowrap')}>
                    {count(usage[of])}
                  </td>
                ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

const kinds = [
  { label: 'Input tokens', of: 'input_tokens' },
  { label: 'Output tokens', of: 'output_tokens' },
  { label: 'Cache reads', of: 'cache_read_tokens' },
  { label: 'Cache writes', of: 'cache_write_tokens' },
] as const;
