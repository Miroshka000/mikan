import { describe, expect, it } from "vitest";
import { formatTrialTestIDs, parseTrialTestIDs } from "./trial-testers";

describe("trial test Telegram IDs", () => {
  it("parses comma, space, and newline separated unique positive IDs", () => {
    expect(parseTrialTestIDs("")).toEqual([]);
    expect(parseTrialTestIDs("  123, 456\n123; 789 ")).toEqual([123, 456, 789]);
  });

  it("rejects non-numeric, zero, negative, or oversized lists", () => {
    expect(parseTrialTestIDs("abc")).toBeNull();
    expect(parseTrialTestIDs("0")).toBeNull();
    expect(parseTrialTestIDs("-5")).toBeNull();
    expect(parseTrialTestIDs("123, 45x")).toBeNull();
    expect(parseTrialTestIDs(Array.from({ length: 51 }, (_, i) => i + 1).join(","))).toBeNull();
  });

  it("formats IDs cleanly", () => {
    expect(formatTrialTestIDs([])).toBe("");
    expect(formatTrialTestIDs([101, 202])).toBe("101, 202");
  });
});
