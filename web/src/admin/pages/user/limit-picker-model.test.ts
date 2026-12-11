import { describe, expect, it } from "vitest";
import { typedLimit } from "./limit-picker-model";

describe("typedLimit", () => {
  it("takes a whole number from min to max, both ends included", () => {
    expect(typedLimit("1", 1, 100)).toBe(1);
    expect(typedLimit("42", 1, 100)).toBe(42);
    expect(typedLimit("100", 1, 100)).toBe(100);
  });

  it("refuses a number just out of the range", () => {
    expect(typedLimit("0", 1, 100)).toBeNull();
    expect(typedLimit("101", 1, 100)).toBeNull();
  });

  it("takes 0 where the range starts at 0", () => {
    expect(typedLimit("0", 0, 10)).toBe(0);
  });

  it("refuses an empty field rather than read it as 0", () => {
    expect(typedLimit("", 0, 10)).toBeNull();
    expect(typedLimit("   ", 0, 10)).toBeNull();
  });

  it("refuses what is not a whole number", () => {
    // The field starts from the saved value, which the typing filter has not seen.
    expect(typedLimit("1.5", 1, 100)).toBeNull();
    expect(typedLimit("abc", 1, 100)).toBeNull();
  });

  it("reads leading zeros as the number", () => {
    expect(typedLimit("007", 1, 100)).toBe(7);
  });
});
