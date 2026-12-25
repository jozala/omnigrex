import { useEffect } from 'react';

/** Names the page in the title of the document. */
export function useTitle(name: string): void {
  useEffect(() => {
    document.title = `${name} - Omnigrex`;
  }, [name]);
}
