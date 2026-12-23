import { describe, expect, it } from "vitest";

// The strips of the support access and of the addons' developer mode stand over every page, with
// the way to end each. A page that takes the whole window (the site builder) starts below them.
// What covers them on purpose, the dialogs and drawers, is in app.css.
const styles = import.meta.glob<string>("./**/*.css", { query: "?raw", import: "default", eager: true });

const fixedRules = Object.entries(styles).flatMap(([file, css]) => [...css.matchAll(/([^{}]+)\{([^{}]*position:\s*fixed[^{}]*)\}/g)].map((m) => ({ rule: `${file} ${m[1]!.trim()}`, body: m[2]! })));

describe("a page's layer over the window", () => {
  it("is looked for in the styles that have one", () => {
    expect(fixedRules.map((r) => r.rule)).toContain("./site-builder/site-builder.css .sb");
  });

  it.each(fixedRules)("$rule starts below the strips across the top", ({ body }) => {
    expect(body).toMatch(/(?:^|[;\s])(?:inset|top):[^;]*var\(--bar-h, 0px\)/);
  });
});
