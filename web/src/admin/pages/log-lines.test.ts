import { describe, expect, it } from "vitest";
import { keyedLines } from "./log-lines";

const line = (at: string, text: string) => ({ at, level: "INFO", text });

describe("the keys of a log's lines", () => {
  it("stay with each line as the tail moves on", () => {
    const first = [line("12:00:01", "a"), line("12:00:01", "b"), line("12:00:02", "c")];
    const next = [...first.slice(1), line("12:00:03", "d")];
    const keyOf = (lines: typeof first) => new Map(keyedLines(lines).map((x) => [x.line.text, x.key]));
    const before = keyOf(first);
    const after = keyOf(next);
    for (const text of ["b", "c"]) expect(after.get(text)).toBe(before.get(text));
  });

  it("tell apart the lines written alike at one time", () => {
    const keys = keyedLines([line("12:00:01", "retry"), line("12:00:01", "retry"), line("12:00:02", "retry")]).map((x) => x.key);
    expect(new Set(keys).size).toBe(3);
  });
});
