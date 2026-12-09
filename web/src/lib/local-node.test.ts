import { describe, expect, it } from "vitest";
import { copyTargets, idleOwn, nodesHealth, ownNode, runningNodes } from "./local-node";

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

describe("copyTargets", () => {
  it("are the nodes that run, the one picked kept", () => {
    expect(copyTargets([own, nl, de], true, 3)).toEqual({ targets: [own, nl, de], chosen: 3 });
    expect(copyTargets([own, nl], true, 1)).toEqual({ targets: [own, nl], chosen: 1 });
  });

  it("leave an idle own node out, and a copy from it goes to the first node that serves", () => {
    expect(copyTargets([own, off, nl], false, 1)).toEqual({ targets: [off, nl], chosen: 2 });
    expect(copyTargets([own, nl], false, 2)).toEqual({ targets: [nl], chosen: 2 });
  });

  it("keep the pick while nothing can take it: the nodes are loading, or none serves", () => {
    expect(copyTargets([], false, 1)).toEqual({ targets: [], chosen: 1 });
    expect(copyTargets([own, off], false, 1)).toEqual({ targets: [off], chosen: 1 });
  });
});

describe("nodesHealth", () => {
  it("counts the nodes turned on and those that do not answer", () => {
    expect(nodesHealth([own, nl, de, off], false)).toEqual({ total: 2, down: 1 });
    expect(nodesHealth([own, nl], true)).toEqual({ total: 2, down: 0 });
    expect(nodesHealth([], false)).toEqual({ total: 0, down: 0 });
  });
});
