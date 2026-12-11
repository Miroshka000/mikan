import { isValidElement, type ReactElement, type ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { Markdown } from "./markdown";

/** The keys given twice among the children of one element, anywhere in the tree. */
function repeatedKeys(node: ReactNode, out: string[] = []): string[] {
  if (Array.isArray(node)) {
    const seen = new Set<string>();
    for (const child of node) {
      if (!isValidElement(child) || child.key === null) continue;
      if (seen.has(child.key)) out.push(child.key);
      seen.add(child.key);
    }
    for (const child of node) repeatedKeys(child, out);
    return out;
  }
  if (isValidElement<{ children?: ReactNode }>(node)) repeatedKeys(node.props.children, out);
  return out;
}

const tree = (text: string) => Markdown({ text });

describe("the keys of the Markdown's nodes", () => {
  it("are not given twice in a paragraph of several lines", () => {
    expect(repeatedKeys(tree("first **line**\nsecond **line**\nthird"))).toEqual([]);
  });

  it("leave the page as it was: a line break in the text is one on the page", () => {
    expect(renderToStaticMarkup(tree("first **line**\nsecond *one*"))).toBe('<div class="md"><p>first <strong>line</strong><br/>second <em>one</em></p></div>');
  });

  it("are not given twice around italics, images and links", () => {
    const text = "a *b* c **d** ![x](https://e.test/1.png) f *g* [h](https://e.test) ![y](https://e.test/2.png) i";
    expect(repeatedKeys(tree(text))).toEqual([]);
    expect(repeatedKeys(tree(`- ${text}\n  ${text}\n- ${text}`))).toEqual([]);
    expect(repeatedKeys(tree(`> ${text}\n> ${text}`))).toEqual([]);
  });

  it("are the places of the blocks among them", () => {
    const blocks = tree("# a\n\npara\n---\n- x\n> q").props.children as ReactElement[];
    expect(blocks.map((b) => [b.type, b.key])).toEqual([
      ["h1", "0"],
      ["p", "1"],
      ["hr", "2"],
      ["ul", "3"],
      ["blockquote", "4"],
    ]);
  });
});

describe("the blocks of the Markdown", () => {
  it("are drawn each as its element", () => {
    const text = "# One\n## Two ##\n#### Four\n####### Seven\n\n---\n- a *i*\n  more\n* b\n1. x\n2) y\n> q\n>r\nafter\n```js\n<b>code</b>\n\n# not a heading\n```\npara **b**\nline two\n- - -";
    expect(renderToStaticMarkup(tree(text))).toBe(
      '<div class="md"><h1>One</h1><h2>Two</h2><h3>Four</h3><p>####### Seven</p><hr/><ul><li>a <em>i</em><br/>more</li><li>b</li></ul><ol><li>x</li><li>y</li></ol><blockquote>q<br/>r</blockquote><p>after</p><pre><code>&lt;b&gt;code&lt;/b&gt;\n\n# not a heading</code></pre><p>para <strong>b</strong><br/>line two</p><hr/></div>',
    );
  });

  it("take any line break, and a fence left open runs to the end of the text", () => {
    expect(renderToStaticMarkup(Markdown({ text: "a\r\nb\rc\n\n```\nopen to the end\n- x", className: "doc" }))).toBe('<div class="doc"><p>a<br/>b<br/>c</p><pre><code>open to the end\n- x</code></pre></div>');
  });
});
