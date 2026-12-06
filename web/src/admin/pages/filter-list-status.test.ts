import { describe, expect, it } from "vitest";
import { failureText, listStatus, type IngressList } from "./filter-list-status";

const list = (over: Partial<IngressList>): IngressList => ({
  id: 1,
  name: "Scanners",
  url: "https://lists.example/scan.txt",
  enabled: true,
  count: 0,
  skipped: 0,
  response_code: 0,
  created_at: "2026-12-05T00:00:00Z",
  ...over,
});

const limits = { max_networks: 20000, max_total: 50000 };

describe("a list's status", () => {
  it.each([
    [{ enabled: false, checked_at: "2026-12-05T01:00:00Z" }, "off"],
    [{}, "waiting"],
    [{ checked_at: "2026-12-05T01:00:00Z", error: "timeout" as const }, "failing"],
    [{ checked_at: "2026-12-05T01:00:00Z", fetched_at: "2026-12-05T00:30:00Z", error: "status" as const }, "failing"],
    [{ checked_at: "2026-12-05T01:00:00Z", fetched_at: "2026-12-05T01:00:00Z", count: 12 }, "ok"],
  ])("%o is %s", (over, want) => {
    expect(listStatus(list(over))).toBe(want);
  });
});

describe("why a download failed", () => {
  it("says nothing of a list that did not fail", () => {
    expect(failureText(list({ checked_at: "2026-12-05T01:00:00Z" }), limits)).toBe("");
  });

  it("shows a code it has no words for as it is", () => {
    expect(failureText(list({ error: "brand_new" as IngressList["error"] }), limits)).toBe("brand_new");
  });
});
