import { SquareArrowOutUpRight } from 'lucide-react';
import type { ReactNode } from 'react';

/** A link that leaves Omnigrex, which its icon and its description say (RD-10). It opens beside the page. */
export function ExternalLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <a href={href} target="_blank" rel="noopener noreferrer" title="Leaves Omnigrex">
      {children}
      <SquareArrowOutUpRight className="ms-1 inline size-[0.8em] align-baseline" />
    </a>
  );
}
