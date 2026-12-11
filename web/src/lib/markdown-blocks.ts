// The blocks of the Markdown the admin writes (markdown.tsx draws them), read line by line:
// fenced code, headings, rules, lists, quotes and paragraphs. A blank line is no block of its
// own: it ends a list, a quote or a paragraph, and inside fenced code it is a line of the code.

const HEADING = /^(#{1,6})\s+(.*)$/;
const BULLET = /^\s*[-*+]\s+(.*)$/;
const NUMBER = /^\s*\d{1,3}[.)]\s+(.*)$/;
const QUOTE = /^\s*>\s?(.*)$/;
const RULE = /^\s*([-*_])(\s*\1){2,}\s*$/;
const FENCE = /^\s*```/;

/** A block of the text: Markdown draws each as one element. */
export type MarkdownBlock =
  | { kind: "code"; text: string }
  | { kind: "heading"; level: number; text: string }
  | { kind: "rule" }
  | { kind: "list"; ordered: boolean; items: string[][] }
  | { kind: "quote"; lines: string[] }
  | { kind: "paragraph"; lines: string[] };

/** A block read from the lines and the line after it. */
type Read = { block: MarkdownBlock; next: number };

/** The blocks of md in their order. */
export function markdownBlocks(text: string): MarkdownBlock[] {
  const src = text.replace(/\r\n?/g, "\n").split("\n");
  const out: MarkdownBlock[] = [];
  let i = 0;
  while (i < src.length) {
    if (src[i]!.trim() === "") {
      i++;
      continue;
    }
    const read = readBlock(src, i);
    out.push(read.block);
    i = read.next;
  }
  return out;
}

/** The block that starts at line i, which is not blank. */
function readBlock(src: string[], i: number): Read {
  const line = src[i]!;
  if (FENCE.test(line)) return readCode(src, i);
  const h = HEADING.exec(line);
  if (h) return { block: { kind: "heading", level: Math.min(h[1]!.length, 3), text: h[2]!.replace(/\s+#+\s*$/, "") }, next: i + 1 };
  if (RULE.test(line)) return { block: { kind: "rule" }, next: i + 1 };
  const list = BULLET.test(line) ? BULLET : NUMBER.test(line) ? NUMBER : null;
  if (list) return readList(src, i, list);
  if (QUOTE.test(line)) return readQuote(src, i);
  return readParagraph(src, i);
}

/** The lines between the fences; a fence left open runs to the end of the text. */
function readCode(src: string[], start: number): Read {
  const code: string[] = [];
  let i = start + 1;
  while (i < src.length && !FENCE.test(src[i]!)) code.push(src[i++]!);
  return { block: { kind: "code", text: code.join("\n") }, next: i + 1 };
}

/** Items of one kind; an indented line goes on with the item above it. */
function readList(src: string[], start: number, list: RegExp): Read {
  const items: string[][] = [];
  let i = start;
  while (i < src.length && src[i]!.trim() !== "") {
    const m = list.exec(src[i]!);
    if (m) items.push([m[1]!]);
    else if (items.length && /^\s+\S/.test(src[i]!)) items[items.length - 1]!.push(src[i]!.trim());
    else break;
    i++;
  }
  return { block: { kind: "list", ordered: list === NUMBER, items }, next: i };
}

function readQuote(src: string[], start: number): Read {
  const quoted: string[] = [];
  let i = start;
  while (i < src.length && QUOTE.test(src[i]!)) quoted.push(QUOTE.exec(src[i++]!)![1]!);
  return { block: { kind: "quote", lines: quoted }, next: i };
}

/** Lines up to a blank one or to one that starts another block. */
function readParagraph(src: string[], start: number): Read {
  const para: string[] = [];
  let i = start;
  while (i < src.length && src[i]!.trim() !== "" && !startsBlock(src[i]!)) para.push(src[i++]!);
  return { block: { kind: "paragraph", lines: para }, next: i };
}

function startsBlock(line: string): boolean {
  return HEADING.test(line) || FENCE.test(line) || BULLET.test(line) || NUMBER.test(line) || QUOTE.test(line) || RULE.test(line);
}
