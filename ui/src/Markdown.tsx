import { createContext, type JSX, useContext, useId } from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import remarkBreaks from 'remark-breaks';
import remarkGfm from 'remark-gfm';

const protocols = ['http:', 'https:', 'mailto:'];

/** Leaves a link to another site or a person. Any other one, also a relative one, is none. */
function onlySafe(url: string): string | undefined {
  return URL.canParse(url) && protocols.includes(new URL(url).protocol) ? url : undefined;
}

const InLink = createContext(false);

function Link({ id, href, children, 'aria-label': label }: JSX.IntrinsicElements['a']) {
  if (!href) {
    return children;
  }
  if (href.startsWith('#')) {
    return (
      <a id={id} href={href} aria-label={label}>
        {children}
      </a>
    );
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
  const shifted = headings.map((heading, index) => {
    const Heading = headings[Math.min(index + under, headings.length - 1)] ?? 'h6';
    // The one above footnotes has the same ID in every text of the page.
    return [heading, ({ children }: JSX.IntrinsicElements['h1']) => <Heading>{children}</Heading>];
  });
  return { a: Link, img: Image, ...Object.fromEntries(shifted) };
}

const components = { 1: componentsUnder(1), 2: componentsUnder(2) };

type Props = {
  text: string;
  /** The level of the heading above the text. */
  under?: 1 | 2;
  /** Whether the text is a file, in which a single line break is a space. In a comment it breaks the line. */
  file?: boolean;
};

/**
 * Text that an agent or a person wrote, whom nobody has to trust: HTML in it stays text, and it loads nothing.
 */
export function Markdown({ text, under = 2, file = false }: Props) {
  // Two texts of the page may have a footnote with the same name.
  const footnotes = useId();
  return (
    <div className="markdown">
      <ReactMarkdown
        remarkPlugins={file ? [remarkGfm] : [remarkGfm, remarkBreaks]}
        remarkRehypeOptions={{ clobberPrefix: footnotes }}
        components={components[under]}
        urlTransform={(url) => (url.startsWith(`#${footnotes}`) ? url : onlySafe(url))}
      >
        {text}
      </ReactMarkdown>
    </div>
  );
}

/** The words of a Markdown text, without its signs and its form. */
export function Words({ text }: { text: string }) {
  return (
    <ReactMarkdown remarkPlugins={[remarkGfm]} allowedElements={[]} unwrapDisallowed>
      {text}
    </ReactMarkdown>
  );
}
