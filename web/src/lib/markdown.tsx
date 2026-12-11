import { Fragment, type AnchorHTMLAttributes, type ReactNode } from "react";
import { inlineMarkdown } from "./inline-md";
import { markdownBlocks, type MarkdownBlock } from "./markdown-blocks";

// The Markdown the admin writes for the subscription page (instructions, text blocks):
// headings, paragraphs, lists, quotes, code, rules and images, with the inline marks of
// release notes (inline-md.tsx) plus *italic*. Built as React nodes, never as HTML, so a
// text cannot put markup on the page; links and images go only to https.

type LinkProps = (href: string) => AnchorHTMLAttributes<HTMLAnchorElement>;

const IMAGE = /!\[([^\]]*)\]\(\s*(https:\/\/[^\s)]+)(?:\s+"[^"]*")?\s*\)/g;
const ITALIC = /(^|[^*\w])\*([^*\s][^*\n]*?)\*(?![*\w])|(^|[^_\w])_([^_\s][^_\n]*?)_(?![_\w])/g;

// Each function below keys its own list from 0 or by offsets in its own text, so a list made
// of the lists of several calls keeps each in a Fragment keyed by where its text starts:
// spread into one, their keys would repeat, which React cannot match between renders.

function inline(text: string, link?: LinkProps): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  // Images first: their alt text is not marked up, their link is not a link.
  for (const m of text.matchAll(IMAGE)) {
    const at = m.index ?? 0;
    if (at > last) out.push(<Fragment key={`t${last}`}>{italics(text.slice(last, at), link)}</Fragment>);
    out.push(<img key={`i${at}`} src={m[2]} alt={m[1] ?? ""} loading="lazy" decoding="async" referrerPolicy="no-referrer" />);
    last = at + m[0].length;
  }
  if (last < text.length) out.push(<Fragment key={`t${last}`}>{italics(text.slice(last), link)}</Fragment>);
  return out;
}

function italics(text: string, link?: LinkProps): ReactNode[] {
  const out: ReactNode[] = [];
  let last = 0;
  for (const m of text.matchAll(ITALIC)) {
    const lead = m[1] ?? m[3] ?? "";
    const at = (m.index ?? 0) + lead.length;
    if (at > last) out.push(<Fragment key={`t${last}`}>{marks(text.slice(last, at), link)}</Fragment>);
    out.push(<em key={`e${at}`}>{marks(m[2] ?? m[4] ?? "", link)}</em>);
    last = (m.index ?? 0) + m[0].length;
  }
  if (last < text.length) out.push(<Fragment key={`t${last}`}>{marks(text.slice(last), link)}</Fragment>);
  return out;
}

/** inlineMarkdown with the caller's props on its links (the Mini App opens them outside). */
function marks(text: string, link?: LinkProps): ReactNode[] {
  return inlineMarkdown(text).map((n, i) => {
    if (link && typeof n === "object" && n !== null && "type" in n && n.type === "a") {
      const props = n.props as AnchorHTMLAttributes<HTMLAnchorElement>;
      return <a key={i} {...props} {...link(props.href ?? "")} />;
    }
    return <Fragment key={i}>{n}</Fragment>;
  });
}

/** Lines joined as typed: a line break in the text is one on the page. */
function lines(ls: string[], link?: LinkProps): ReactNode[] {
  return ls.map((l, i) => (
    <Fragment key={i}>
      {i > 0 && <br />}
      {inline(l, link)}
    </Fragment>
  ));
}

/** The blocks of md as React nodes. */
export function Markdown({ text, className = "md", link }: { text: string; className?: string; link?: LinkProps }) {
  return <div className={className}>{markdownBlocks(text).map((b, key) => blockNode(b, key, link))}</div>;
}

/** A block as its element, keyed by its place among the blocks. */
function blockNode(b: MarkdownBlock, key: number, link?: LinkProps): ReactNode {
  switch (b.kind) {
    case "code":
      return (
        <pre key={key}>
          <code>{b.text}</code>
        </pre>
      );
    case "heading": {
      const content = inline(b.text, link);
      return b.level === 1 ? <h1 key={key}>{content}</h1> : b.level === 2 ? <h2 key={key}>{content}</h2> : <h3 key={key}>{content}</h3>;
    }
    case "rule":
      return <hr key={key} />;
    case "list": {
      const lis = b.items.map((it, n) => <li key={n}>{lines(it, link)}</li>);
      return b.ordered ? <ol key={key}>{lis}</ol> : <ul key={key}>{lis}</ul>;
    }
    case "quote":
      return <blockquote key={key}>{lines(b.lines, link)}</blockquote>;
    case "paragraph":
      return <p key={key}>{lines(b.lines, link)}</p>;
  }
}
