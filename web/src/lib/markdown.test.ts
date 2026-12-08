import { isValidElement, type ReactNode } from "react";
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
});
