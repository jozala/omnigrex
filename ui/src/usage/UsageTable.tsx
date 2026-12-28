// biome-ignore-all lint/a11y/noRedundantRoles: the styles change the display of the table and its parts, for which some browsers take away their roles.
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
 * What each row used, as a list with the cost beside the name, or below it where that is too narrow. With the token counts
 * it is a table where there is room for its columns, and else a card for each row. For a screen reader it is a table in
 * each case, for which each part names its role.
 */
export function UsageTable({ of, rows, tokens }: Props) {
  const repositories = rows.some(({ repository }) => repository);
  const header = 'px-4 py-2.5 font-medium wrap-normal text-muted-foreground';
  const row = cn(
    'border-b border-border px-4 last:border-b-0 md:px-5',
    tokens
      ? 'grid gap-1 py-3.5 @5xl:table-row'
      : 'grid items-center gap-x-4 py-3 @xs:grid-cols-[minmax(0,1fr)_fit-content(35%)]',
    // What a cost of many lines needs more goes below the repository, and not between it and the name.
    !tokens && repositories && '@xs:grid-rows-[auto_1fr]',
  );
  const table = '@5xl:table-cell @5xl:px-4 @5xl:py-3.5 @5xl:align-top';
  const name = cn('text-start font-semibold', tokens && ['min-w-0', table, '@5xl:min-w-56']);
  /** In a card the name of the column stands before its value, or above it where they are too wide for one line. */
  const value = tokens
    ? cn(
        'flex flex-wrap gap-x-4 before:shrink-0 before:font-normal before:text-muted-foreground before:content-[attr(data-label)] @5xl:before:hidden',
        table,
      )
    : '';
  const figure = cn(value, 'tabular-nums', tokens ? 'text-end' : '@xs:text-end');
  return (
    <div className={cn('@container min-w-0 rounded-lg border border-border bg-card', !tokens && 'max-w-3xl')}>
      <table role="table" className={cn('block', tokens && '@5xl:table @5xl:w-full')}>
        <thead role="rowgroup" className={cn('sr-only', tokens && '@5xl:not-sr-only @5xl:table-header-group')}>
          <tr role="row" className="border-b border-border">
            <th role="columnheader" scope="col" className={cn(header, 'text-start')}>
              {of}
            </th>
            {repositories && (
              <th role="columnheader" scope="col" className={cn(header, 'text-start')}>
                Repository
              </th>
            )}
            <th role="columnheader" scope="col" className={cn(header, 'text-end')}>
              Estimated cost
            </th>
            {tokens &&
              kinds.map(({ label }) => (
                <th key={label} role="columnheader" scope="col" className={cn(header, 'text-end')}>
                  {label}
                </th>
              ))}
          </tr>
        </thead>
        <tbody role="rowgroup" className={cn('block', tokens && '@5xl:table-row-group')}>
          {rows.map(({ key, name: called, repository, usage }) => (
            <tr key={key} role="row" className={row}>
              <th role="rowheader" scope="row" className={name}>
                {called}
              </th>
              {repositories && (
                <td
                  role="cell"
                  data-label="Repository"
                  className={cn(value, tokens ? '@5xl:min-w-40' : 'self-start text-muted-foreground')}
                >
                  <span className="ms-auto min-w-0 text-end @5xl:inline-block @5xl:max-w-48 @5xl:text-start @5xl:wrap-break-word">
                    {repository}
                  </span>
                </td>
              )}
              <td
                role="cell"
                data-label="Estimated cost"
                className={cn(
                  figure,
                  'font-semibold',
                  !tokens && '@xs:col-start-2 @xs:row-start-1',
                  !tokens && repositories && '@xs:row-span-2',
                )}
              >
                <span className="ms-auto min-w-0">
                  <Cost usage={usage} />
                </span>
              </td>
              {tokens &&
                kinds.map(({ label, of }) => (
                  <td key={label} role="cell" data-label={label} className={cn(figure, 'whitespace-nowrap')}>
                    <span className="ms-auto">{count(usage[of])}</span>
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
