import { describe, expect, it } from "vitest";
import { idleOwn, nodesHealth, ownNode, runningNodes } from "./local-node";

const own = { id: 1, local: true, enabled: true, status: "unknown" };
const nl = { id: 2, local: false, enabled: true, status: "ok" };
const de = { id: 3, local: false, enabled: true, status: "error" };
const off = { id: 4, local: false, enabled: false, status: "error" };

describe("the panel's own node", () => {
  it("is the local one while the panel runs it", () => {
    expect(ownNode([nl, own], true)).toBe(own);
    expect(ownNode([nl], true)).toBeUndefined();
    expect(ownNode(undefined, true)).toBeUndefined();
  });

  it("is none on a panel installed alone, even with one from a backup", () => {
    expect(ownNode([own, nl], false)).toBeUndefined();
    expect(idleOwn(own, false)).toBe(true);
    expect(idleOwn(own, true)).toBe(false);
    expect(idleOwn(nl, false)).toBe(false);
  });

  it("is left out of the nodes that run only when idle", () => {
    expect(runningNodes([own, nl], true)).toEqual([own, nl]);
    expect(runningNodes([own, nl], false)).toEqual([nl]);
  });
});

describe("nodesHealth", () => {
  it("counts the nodes turned on and those that do not answer", () => {
    expect(nodesHealth([own, nl, de, off], false)).toEqual({ total: 2, down: 1 });
    expect(nodesHealth([own, nl], true)).toEqual({ total: 2, down: 0 });
    expect(nodesHealth([], false)).toEqual({ total: 0, down: 0 });
  });
});
