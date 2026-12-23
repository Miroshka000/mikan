import { describe, expect, it } from "vitest";
import { plainLine, plainText, shownText } from "./plain-text";

describe("an addon's text among the panel's own", () => {
  it("is one line of what can be seen", () => {
    expect(plainLine("  Saved\n\t3 rules \u2028 of 5 ")).toBe("Saved 3 rules of 5");
    expect(plainLine("Правило «A» — готово ✓ 👍")).toBe("Правило «A» — готово ✓ 👍");
  });

  it("has nothing that hides or reorders what is around it", () => {
    for (const hidden of ["\u202e", "\u2066", "\u200b", "\u200f", "\u00ad", "\ufeff", "\ufff9", "\u0000", "\u001b", "\u0085", "\u3164", "\ufffd", "\ud800", "\u{e0041}"]) {
      expect(plainLine(`a${hidden}b`).replace(" ", ""), hidden.codePointAt(0)!.toString(16)).toBe("ab");
    }
    expect(plainLine("\u200b\u202e \u2060")).toBe("");
  });

  it("has no pile of marks over the lines around", () => {
    expect(plainLine(`a${"\u0301".repeat(50)}b`)).toBe(`a${"\u0301".repeat(4)}b`);
  });

  it("keeps the lines of a longer text, two breaks at most together", () => {
    expect(plainText(" one \r\ntwo\u202e\n\n\n\n three\n")).toBe("one\ntwo\n\nthree");
    expect(plainText("\n\u200b\n")).toBe("");
  });
});

describe("a text before it is copied", () => {
  it("shows what the eye would miss, and keeps the rest as it is", () => {
    expect(shownText("ls -la\n\t# ok")).toBe("ls -la\n\t# ok");
    expect(shownText("sudo\u200b rm\u202e x")).toBe("sudo[U+200B] rm[U+202E] x");
    expect(shownText("a\u{e0041}b")).toBe("a[U+E0041]b");
    expect(shownText("a\r\nb\rc")).toBe("a\nb[U+000D]c");
  });
});
