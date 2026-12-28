import type { ReactNode } from 'react';
import { Behind } from '../live/Behind';
import { finger } from './links';

type Props = {
  title: string;
  /** What the breadcrumb calls the page. */
  name: string;
  /** The pages between Home and this one, each with its address. */
  way?: { name: string; href: string }[];
  /** What stands right below the title. */
  below?: ReactNode;
  /** Whether the contents follow what changes, so that the page says when they do not. */
  follows?: boolean;
  children: ReactNode;
};

/** What every page but Home has: the way back, its title, and its contents below. More attributes are for its element. */
export function Page({ title, name, way = [], below, follows = false, children, ...rest }: Props) {
  return (
    <div className="@container/page grid min-w-0 gap-8 text-base md:text-sm" {...rest}>
      {follows && <Behind />}
      <header className="grid min-w-0 gap-2">
        <nav aria-label="Breadcrumb" className="text-sm text-muted-foreground">
          {[{ name: 'Home', href: '/' }, ...way].map((place) => (
            <span key={place.href}>
              <a href={place.href} className={`${finger} text-muted-foreground underline`}>
                {place.name}
              </a>{' '}
              /{' '}
            </span>
          ))}
          {name}
        </nav>
        <h1 className="text-xl leading-snug font-bold text-balance md:text-2xl">{title}</h1>
        {below}
      </header>
      {children}
    </div>
  );
}
