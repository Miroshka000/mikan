import { describe, expect, it } from "vitest";
import type { UsersSearch } from "../../search";
import { filterKeyOf, selectionFor, type Selection } from "./selection";

const search = (s: Partial<UsersSearch> = {}): UsersSearch => ({ state: "all", q: "", ...s });

describe("the choice of the users page", () => {
  const of = filterKeyOf(search());
  const ticked: Selection = { of, ids: new Set([3, 5]), matching: false };

  it("stays as it is while the filter does", () => {
    expect(selectionFor(ticked, of)).toBe(ticked);
    // The hidden left out are the page's default: written out or not, the same filter.
    expect(selectionFor(ticked, filterKeyOf(search({ hidden: "hide" })))).toBe(ticked);
  });

  it("ends once the filter changes, however: the rows ticked and everyone matching", () => {
    const byFilter: Selection = { ...ticked, matching: true };
    for (const other of [search({ state: "expired" }), search({ q: "anna" }), search({ folder: 2 }), search({ hidden: "show" })]) {
      expect(selectionFor(byFilter, filterKeyOf(other))).toEqual({ of: filterKeyOf(other), ids: new Set(), matching: false });
    }
  });
});
