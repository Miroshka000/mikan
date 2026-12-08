import { describe, expect, it } from "vitest";
import { noneOrId, positiveId } from "./search";

describe("an id in the address", () => {
  it("is a whole number from 1, as a number or as text", () => {
    expect(positiveId(7)).toBe(7);
    expect(positiveId("7")).toBe(7);
  });

  it("is none for anything else: below 1, a fraction, not a number", () => {
    for (const v of [-1, 0, 1.5, "-1", "1.5", "", "abc", null, undefined, true, 2 ** 60]) expect(positiveId(v)).toBeUndefined();
  });

  it("of a filter may be none", () => {
    expect(noneOrId("none")).toBe("none");
    expect(noneOrId("3")).toBe(3);
    expect(noneOrId("x")).toBeUndefined();
  });
});
