import type { Schemas } from "../../api/client";

type LogLine = Schemas["LogLine"];

/**
 * The lines of a log's tail, each with a key that stays with it while the tail moves on: its
 * time and text, and which of the lines alike it is. Keyed by their place, every line moved
 * at each poll (new lines push the old ones out at the top) and React drew them all again.
 */
export function keyedLines(lines: readonly LogLine[]): { line: LogLine; key: string }[] {
  const seen = new Map<string, number>();
  return lines.map((line) => {
    const alike = `${line.at}\u0000${line.text}`;
    const n = seen.get(alike) ?? 0;
    seen.set(alike, n + 1);
    return { line, key: `${alike}\u0000${n}` };
  });
}
