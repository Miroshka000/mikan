import { describe, expect, it } from "vitest";
import { onlyLatest, onlyLatestOf } from "./latest";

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

describe("loads of the subscription on screen", () => {
  it("start only for the one shown: a reload of the one switched from loads nothing and calls off nothing", () => {
    const loads = onlyLatestOf<string>();
    loads.show("A");
    loads.show("B");
    const shown = loads.next("B");
    expect(loads.next("A")).toBeNull();
    expect(shown?.aborted).toBe(false);
  });

  it("call off the load of the one switched from, so its late answer does not land", () => {
    const loads = onlyLatestOf<string>();
    loads.show("A");
    const left = loads.next("A");
    loads.show("B");
    loads.next("B");
    expect(left?.aborted).toBe(true);
  });

  it("call off the last one when the page leaves", () => {
    const loads = onlyLatestOf<string>();
    loads.show("A");
    const last = loads.next("A");
    loads.stop();
    expect(last?.aborted).toBe(true);
  });
});
