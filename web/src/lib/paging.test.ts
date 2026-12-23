import { describe, expect, it } from "vitest";
import { meets, nextOffset, offsetAfter, pagedItems } from "./paging";

const page = (total: number, ...ids: number[]) => ({ total, items: ids.map((id) => ({ id })) });

describe("nextOffset", () => {
  it("asks for the rows after those loaded while some are left", () => {
    const first = page(5, 1, 2);
    expect(nextOffset(first, [first])).toBe(2);
    const second = page(5, 3, 4);
    expect(nextOffset(second, [first, second])).toBe(4);
  });
  it("stops once every row is loaded", () => {
    const only = page(2, 1, 2);
    expect(nextOffset(only, [only])).toBeUndefined();
    const empty = page(0);
    expect(nextOffset(empty, [empty])).toBeUndefined();
  });
  it("goes by the total of the last page: rows deleted meanwhile end the list sooner", () => {
    const first = page(4, 1, 2);
    const second = page(3, 4);
    expect(nextOffset(second, [first, second])).toBeUndefined();
  });
});

describe("pagedItems", () => {
  it("keeps each row once, where it first came", () => {
    // A row added meanwhile moved the offset: row 2 comes again on the second page.
    expect(pagedItems([page(4, 1, 2), page(4, 2, 3)]).map((x) => x.id)).toEqual([1, 2, 3]);
  });
  it("is empty before any page", () => {
    expect(pagedItems([])).toEqual([]);
  });
});

describe("offsetAfter", () => {
  it("asks for the rows after a page while the list goes on", () => {
    expect(offsetAfter(0, page(1200, 1, 2))).toBe(2);
    expect(offsetAfter(500, page(1200, 3, 4))).toBe(502);
  });
  it("stops at the end of the list, and at a page that came empty", () => {
    expect(offsetAfter(500, page(502, 3, 4))).toBeUndefined();
    expect(offsetAfter(500, page(900))).toBeUndefined();
  });
});

describe("meets", () => {
  it("tells whether the newest page still reaches the one loaded before", () => {
    const before = page(9, 50, 49, 48);
    expect(meets(page(9, 52, 51, 50), before)).toBe(true);
    expect(meets(before, before)).toBe(true);
    expect(meets(page(9, 80, 79, 78), before)).toBe(false);
    expect(meets(page(9), before)).toBe(true);
  });
});
