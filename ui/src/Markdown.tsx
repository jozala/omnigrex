import { createContext, type JSX, memo, useContext, useId } from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import remarkBreaks from 'remark-breaks';
import remarkGfm from 'remark-gfm';
import { ExternalLink } from './components/ExternalLink';

const protocols = ['http:', 'https:', 'mailto:'];

/** Leaves a link to another site or a person. Any other one, also a relative one, is none. */
function onlySafe(url: string): string | undefined {
  return URL.canParse(url) && protocols.includes(new URL(url).protocol) ? url : undefined;
}

const InLink = createContext(false);

/** What the IDs of the footnotes of a text begin with, since two texts of the page may name theirs alike. */
const Footnotes = createContext('');

function Link({ id, href, children, ...rest }: JSX.IntrinsicElements['a']) {
  const footnotes = useContext(Footnotes);
  if (!href) {
    return children;
  }
  if (href.startsWith('#')) {
    return (
      <a
        id={id}
        href={href}
        aria-label={rest['aria-label']}
        aria-describedby={rest['aria-describedby'] && footnotes + rest['aria-describedby']}
      >
        {children}
      </a>
    );
  }
  const words = <InLink value={true}>{children}</InLink>;
  // People paste the addresses of Work Items, too. A new tab keeps what somebody writes in this one.
  if (new URL(href, window.location.href).origin === window.location.origin) {
    return (
      <a href={href} target="_blank" rel="noopener">
        {words}
      </a>
    );
  }
  return <ExternalLink href={href}>{words}</ExternalLink>;
}

/** An image is a link with its alternative text, since the page loads nothing from other sites. */
function Image({ src, alt }: JSX.IntrinsicElements['img']) {
  const text = alt || 'Image';
  return useContext(InLink) || typeof src !== 'string' ? text : <Link href={src}>{text}</Link>;
}

/** The box scrolls, because a table that did would be none for a screen reader in some browsers. */
function Table({ children }: JSX.IntrinsicElements['table']) {
  return (
    <div className="table-box">
      <table>{children}</table>
    </div>
  );
}

const headings = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6'] as const;

/** Only the heading above the footnotes has an ID. */
function Heading({ as: Level, id, children }: JSX.IntrinsicElements['h1'] & { as: (typeof headings)[number] }) {
  const footnotes = useContext(Footnotes);
  return <Level id={id && footnotes + id}>{children}</Level>;
}

type Level = 1 | 2 | 3;

/** Every heading of the text goes below that of the section that it is in, which has the level `under`. */
function componentsUnder(under: Level): Components {
  const shifted = headings.map((heading, index) => {
    const as = headings[Math.min(index + under, headings.length - 1)] ?? 'h6';
    return [
      heading,
      ({ id, children }: JSX.IntrinsicElements['h1']) => (
        <Heading as={as} id={id}>
          {children}
        </Heading>
      ),
    ];
  });
  return { a: Link, img: Image, table: Table, ...Object.fromEntries(shifted) };
}

const components = { 1: componentsUnder(1), 2: componentsUnder(2), 3: componentsUnder(3) };

/** The level of the heading above the texts. */
export const HeadingsUnder = createContext<Level>(2);

type Props = {
  text: string;
  /** Whether the text is a file, in which a single line break is a space. In a comment it breaks the line. */
  file?: boolean;
};

/**
 * Text that an agent or a person wrote, whom nobody has to trust: HTML in it stays text, and it loads nothing.
 * A page has many texts, and reads them again whenever something changes, so one that did not change is not parsed again.
 */
export const Markdown = memo(function Markdown({ text, file = false }: Props) {
  const footnotes = useId();
  const under = useContext(HeadingsUnder);
  return (
    <div className="markdown">
      <Footnotes value={footnotes}>
        <ReactMarkdown
          remarkPlugins={file ? [remarkGfm] : [remarkGfm, remarkBreaks]}
          remarkRehypeOptions={{ clobberPrefix: footnotes }}
          components={components[under]}
          urlTransform={(url) => (url.startsWith(`#${footnotes}`) ? url : onlySafe(url))}
        >
          {text}
        </ReactMarkdown>
      </Footnotes>
    </div>
  );
});

const words: Components = { img: ({ alt }) => alt };

/**
 * The words of a Markdown text, with those of its images, and without its signs and its form. It parses the text again
 * only when that changes, and not whenever the time beside it goes on.
 */
export const Words = memo(function Words({ text }: { text: string }) {
  return (
    <ReactMarkdown remarkPlugins={[remarkGfm]} components={words} allowedElements={['img']} unwrapDisallowed>
      {text}
    </ReactMarkdown>
  );
});
