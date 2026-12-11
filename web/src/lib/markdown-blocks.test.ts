import { describe, expect, it } from "vitest";
import { markdownBlocks } from "./markdown-blocks";

const paragraph = (...lines: string[]) => ({ kind: "paragraph", lines });

describe("the blocks of a Markdown text", () => {
  it("are none in an empty or blank text", () => {
    expect(markdownBlocks("")).toEqual([]);
    expect(markdownBlocks("\n  \n\t\n")).toEqual([]);
  });

  it("are parted by blank lines, whatever the line breaks", () => {
    expect(markdownBlocks("a\r\nb\rc\n \nd")).toEqual([paragraph("a", "b", "c"), paragraph("d")]);
  });

  it("keep a paragraph's lines as typed", () => {
    expect(markdownBlocks("a  \n  b\n\tc")).toEqual([paragraph("a  ", "  b", "\tc")]);
  });

  it("end a paragraph at a line that starts another block", () => {
    expect(markdownBlocks("a\n# h")).toEqual([paragraph("a"), { kind: "heading", level: 1, text: "h" }]);
    expect(markdownBlocks("a\n```\nc\n```")).toEqual([paragraph("a"), { kind: "code", text: "c" }]);
    expect(markdownBlocks("a\n- b")).toEqual([paragraph("a"), { kind: "list", ordered: false, items: [["b"]] }]);
    expect(markdownBlocks("a\n1. b")).toEqual([paragraph("a"), { kind: "list", ordered: true, items: [["b"]] }]);
    expect(markdownBlocks("a\n> b")).toEqual([paragraph("a"), { kind: "quote", lines: ["b"] }]);
    expect(markdownBlocks("a\n---")).toEqual([paragraph("a"), { kind: "rule" }]);
  });

  it("take headings of one to six marks, drawn at three levels at most", () => {
    expect(markdownBlocks("# One\n## Two\n### Three\n###### Six")).toEqual([
      { kind: "heading", level: 1, text: "One" },
      { kind: "heading", level: 2, text: "Two" },
      { kind: "heading", level: 3, text: "Three" },
      { kind: "heading", level: 3, text: "Six" },
    ]);
    expect(markdownBlocks("####### Seven")).toEqual([paragraph("####### Seven")]);
    expect(markdownBlocks("#NoSpace")).toEqual([paragraph("#NoSpace")]);
    expect(markdownBlocks(" # Indented")).toEqual([paragraph(" # Indented")]);
  });

  it("drop a heading's closing marks only", () => {
    expect(markdownBlocks("## Two ##  ")).toEqual([{ kind: "heading", level: 2, text: "Two" }]);
    expect(markdownBlocks("## C# #hash")).toEqual([{ kind: "heading", level: 2, text: "C# #hash" }]);
    expect(markdownBlocks("#  ")).toEqual([{ kind: "heading", level: 1, text: "" }]);
  });

  it("take fenced code as it is, up to the closing fence", () => {
    expect(markdownBlocks("```js\n# not a heading\n\n  - not a list\n```\nafter")).toEqual([{ kind: "code", text: "# not a heading\n\n  - not a list" }, paragraph("after")]);
    expect(markdownBlocks("  ```\n```")).toEqual([{ kind: "code", text: "" }]);
  });

  it("run a fence left open to the end of the text", () => {
    expect(markdownBlocks("```\na\n\nb")).toEqual([{ kind: "code", text: "a\n\nb" }]);
    expect(markdownBlocks("```")).toEqual([{ kind: "code", text: "" }]);
  });

  it("take three marks of one kind for a rule, before a list", () => {
    for (const line of ["---", "***", "___", "- - -", "* * *", "  -  -  -  ", "-----"]) expect(markdownBlocks(line), line).toEqual([{ kind: "rule" }]);
    expect(markdownBlocks("--")).toEqual([paragraph("--")]);
    expect(markdownBlocks("-*-")).toEqual([paragraph("-*-")]);
  });

  it("gather items of one kind into a list", () => {
    expect(markdownBlocks("- a\n* b\n+ c\n  - d")).toEqual([{ kind: "list", ordered: false, items: [["a"], ["b"], ["c"], ["d"]] }]);
    expect(markdownBlocks("1. a\n2) b\n999. c")).toEqual([{ kind: "list", ordered: true, items: [["a"], ["b"], ["c"]] }]);
    expect(markdownBlocks("1000. a")).toEqual([paragraph("1000. a")]);
    expect(markdownBlocks("-a")).toEqual([paragraph("-a")]);
  });

  it("go on with an item on an indented line", () => {
    expect(markdownBlocks("- a\n  more\n\tand more\n- b")).toEqual([{ kind: "list", ordered: false, items: [["a", "more", "and more"], ["b"]] }]);
  });

  it("end a list at a blank line, a line not indented or an item of the other kind", () => {
    expect(markdownBlocks("- a\n\n- b")).toEqual([
      { kind: "list", ordered: false, items: [["a"]] },
      { kind: "list", ordered: false, items: [["b"]] },
    ]);
    expect(markdownBlocks("- a\nplain")).toEqual([{ kind: "list", ordered: false, items: [["a"]] }, paragraph("plain")]);
    expect(markdownBlocks("- a\n1. b")).toEqual([
      { kind: "list", ordered: false, items: [["a"]] },
      { kind: "list", ordered: true, items: [["b"]] },
    ]);
    expect(markdownBlocks("1. a\n- b")).toEqual([
      { kind: "list", ordered: true, items: [["a"]] },
      { kind: "list", ordered: false, items: [["b"]] },
    ]);
    expect(markdownBlocks("- a\n---")).toEqual([{ kind: "list", ordered: false, items: [["a"]] }, { kind: "rule" }]);
  });

  it("take a rule of spaced marks inside a list for an item", () => {
    expect(markdownBlocks("- a\n- - -")).toEqual([{ kind: "list", ordered: false, items: [["a"], ["- -"]] }]);
  });

  it("gather quoted lines without their marks, up to a line not quoted", () => {
    expect(markdownBlocks("> a\n>b\n  > c\n>\nd")).toEqual([{ kind: "quote", lines: ["a", "b", "c", ""] }, paragraph("d")]);
    expect(markdownBlocks("> a\n\n> b")).toEqual([
      { kind: "quote", lines: ["a"] },
      { kind: "quote", lines: ["b"] },
    ]);
  });
});
