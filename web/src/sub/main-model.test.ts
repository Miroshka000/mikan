import { describe, expect, it } from "vitest";
import { afterFailedSignIn, buyTargets, docOf, packagesFor, subAfterSignIn, type TgSession } from "./main-model";

const root = "https://panel.test/sub";
const subs = [{ token: "aaa" }, { token: "bbb" }];

describe("subAfterSignIn", () => {
  it("keeps the subscription on screen while the account has it", () => {
    expect(subAfterSignIn(root + "/bbb", subs, root)).toBe(root + "/bbb");
  });

  it("shows the account's first subscription before any is on screen", () => {
    expect(subAfterSignIn("", subs, root)).toBe(root + "/aaa");
  });

  it("shows the first one when the account no longer has the one on screen", () => {
    expect(subAfterSignIn(root + "/ccc", subs, root)).toBe(root + "/aaa");
  });

  it("knows the one on screen by its whole token", () => {
    expect(subAfterSignIn(root + "/xbbb", subs, root)).toBe(root + "/aaa");
    expect(subAfterSignIn(root + "/bbbx", subs, root)).toBe(root + "/aaa");
  });

  it("keeps the address on screen as it is, whatever comes before the token", () => {
    expect(subAfterSignIn("https://other.test/x/bbb", subs, root)).toBe("https://other.test/x/bbb");
  });
});

describe("afterFailedSignIn", () => {
  it("leaves the account's subscriptions on screen after a refresh", () => {
    const signedIn: TgSession = { state: "ok", subs: [{ token: "aaa", name: "A" }] };
    expect(afterFailedSignIn(signedIn)).toBe(signedIn);
  });

  it("shows the failure of a first sign-in", () => {
    expect(afterFailedSignIn({ state: "loading", subs: [] })).toEqual({ state: "failed", subs: [] });
  });

  it("shows the failure for an account that had no subscription", () => {
    expect(afterFailedSignIn({ state: "none", subs: [] })).toEqual({ state: "failed", subs: [] });
  });

  it("shows the failure while no subscription is on screen", () => {
    expect(afterFailedSignIn({ state: "ok", subs: [] })).toEqual({ state: "failed", subs: [] });
  });

  it("keeps subscriptions only of a sign-in that went through", () => {
    expect(afterFailedSignIn({ state: "failed", subs: [{ token: "aaa", name: "A" }] })).toEqual({ state: "failed", subs: [] });
  });

  it("shows a failure again as a new state", () => {
    const failed: TgSession = { state: "failed", subs: [] };
    expect(afterFailedSignIn(failed)).not.toBe(failed);
    expect(afterFailedSignIn(failed)).toEqual(failed);
  });
});

describe("packagesFor", () => {
  const offers = { packages: [{ id: 1 }] };

  it("gives what was loaded for the subscription on screen", () => {
    expect(packagesFor({ token: "aaa", data: offers }, "aaa")).toBe(offers);
  });

  it("gives nothing of another subscription", () => {
    expect(packagesFor({ token: "aaa", data: offers }, "bbb")).toBeNull();
    expect(packagesFor({ token: "aaa", data: offers }, "")).toBeNull();
  });

  it("gives nothing before anything loads", () => {
    expect(packagesFor(null, "aaa")).toBeNull();
  });
});

describe("buyTargets", () => {
  it("offers more of the main traffic for a package of no group", () => {
    expect(buyTargets([{}], true)).toEqual({ main: true, pools: new Set() });
  });

  it("offers more of each group with a package, each once", () => {
    const targets = buyTargets([{ pool: "EU" }, { pool: "US" }, { pool: "EU" }], true);
    expect(targets?.main).toBe(false);
    expect([...(targets?.pools ?? [])]).toEqual(["EU", "US"]);
  });

  it("offers both when the main traffic and a group have packages", () => {
    expect(buyTargets([{ pool: "EU" }, {}], true)).toEqual({ main: true, pools: new Set(["EU"]) });
  });

  it("takes a package of an empty group name for the main traffic's", () => {
    expect(buyTargets([{ pool: "" }], true)).toEqual({ main: true, pools: new Set() });
  });

  it("offers nothing without packages", () => {
    expect(buyTargets([], true)).toBeUndefined();
  });

  it("offers nothing while the page does not show the packages", () => {
    expect(buyTargets([{}, { pool: "EU" }], false)).toBeUndefined();
    expect(buyTargets([], false)).toBeUndefined();
  });
});

describe("docOf", () => {
  it("opens the instruction of the entry", () => {
    expect(docOf({ doc: 7 })).toBe(7);
  });

  it("opens instruction 0", () => {
    expect(docOf({ doc: 0 })).toBe(0);
  });

  it("opens none for an entry of the page", () => {
    expect(docOf(null)).toBeNull();
    expect(docOf(undefined)).toBeNull();
    expect(docOf({})).toBeNull();
  });

  it("takes no id that is not a number", () => {
    expect(docOf({ doc: "7" })).toBeNull();
    expect(docOf({ doc: null })).toBeNull();
    expect(docOf("doc")).toBeNull();
  });
});
