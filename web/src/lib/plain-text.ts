// A text somebody else wrote, such as an addon's page, fit to stand among the panel's own: what
// spec.CleanText does on the server. It is plain text still, and React escapes it.

// The characters that are none to look at, or change how others look: controls, formats with the
// bidi marks among them, separators of lines, what shows as nothing whatever the font, a half of a
// pair, and U+FFFD, which stands for what was no text.
const HIDDEN = /[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\uFFFD]/gu;
const BREAKS = /[\t\n\v\f\r\u0085\u2028\u2029]/g;
// Scripts put a few marks over and under a letter; a pile of them is drawn over the lines around.
const PILE_OF_MARKS = /(\p{M}{4})\p{M}+/gu;

/** The text as one line; empty when there is nothing in it to see. */
export function plainLine(s: string): string {
  return s.replace(BREAKS, " ").replace(HIDDEN, "").replace(PILE_OF_MARKS, "$1").replace(/\s+/g, " ").trim();
}

/** The text with its own lines, each as plainLine has it, and one empty line between them at most. */
export function plainText(s: string): string {
  return s
    .split(/\r\n|[\n\r]/)
    .map(plainLine)
    .join("\n")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

/** The text with each hidden character named in its place: what is about to be copied may hold more than the eye sees. */
export function shownText(s: string): string {
  return s.replaceAll("\r\n", "\n").replace(HIDDEN, (c) => (c === "\n" || c === "\t" ? c : `[U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}]`));
}
