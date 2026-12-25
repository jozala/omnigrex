import { createContext, type JSX, useContext } from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';

const protocols = ['http:', 'https:', 'mailto:'];

/** Leaves a link to another site or a person. Any other one, also a relative one, is none. */
function onlySafe(url: string): string | undefined {
  return URL.canParse(url) && protocols.includes(new URL(url).protocol) ? url : undefined;
}

const InLink = createContext(false);

function Link({ href, children }: JSX.IntrinsicElements['a']) {
  if (!href) {
    return children;
  }
  return (
    <a href={href} target="_blank" rel="noopener noreferrer">
      <InLink value={true}>{children}</InLink>
    </a>
  );
}

/** An image is a link with its alternative text, since the page loads nothing from other sites. */
function Image({ src, alt }: JSX.IntrinsicElements['img']) {
  const text = alt || 'Image';
  return useContext(InLink) || typeof src !== 'string' ? text : <Link href={src}>{text}</Link>;
}

const headings = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6'] as const;

/** Every heading of the text goes below that of the section that it is in, which has the level `under`. */
function componentsUnder(under: 1 | 2): Components {
  const shifted = headings.map((heading, index) => [heading, headings[Math.min(index + under, headings.length - 1)]]);
  return { a: Link, img: Image, ...Object.fromEntries(shifted) };
}

const components = { 1: componentsUnder(1), 2: componentsUnder(2) };

/**
 * Text that an agent or a person wrote, whom nobody has to trust: HTML in it stays text, and it loads nothing.
 */
export function Markdown({ text, under = 2 }: { text: string; under?: 1 | 2 }) {
  return (
    <div className="markdown">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components[under]} urlTransform={onlySafe}>
        {text}
      </ReactMarkdown>
    </div>
  );
}
