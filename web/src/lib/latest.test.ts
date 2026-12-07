import { describe, expect, it } from "vitest";
import { onlyLatest } from "./latest";

describe("loads of which only the latest lands", () => {
  it("cancels the load before a new one", () => {
    const loads = onlyLatest();
    const first = loads.next();
    const second = loads.next();
    expect(first.aborted).toBe(true);
    expect(second.aborted).toBe(false);
  });

  it("cancels the last one when the page leaves, and starts anew after", () => {
    const loads = onlyLatest();
    const last = loads.next();
    loads.stop();
    expect(last.aborted).toBe(true);
    expect(loads.next().aborted).toBe(false);
  });

  it("keeps the loads of another thing", () => {
    const info = onlyLatest();
    const shop = onlyLatest();
    const offers = shop.next();
    info.next();
    info.next();
    expect(offers.aborted).toBe(false);
  });
});
