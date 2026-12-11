import { describe, expect, it } from "vitest";
import type { Schemas } from "../../../api/client";
import { groupByNode, isPicked, movesClients, planParts } from "./security-presets-model";

type Change = Schemas["PostureChange"];

/** A change of the preset on the panel's own node, with `edit` made. */
const change = (edit: Partial<Change> = {}): Change => ({ code: "port", manual: false, node: 0, ...edit });

describe("an offer's box", () => {
  it("is ticked when its protocol is", () => {
    expect(isPicked(change({ optional: true, inbound_id: 7 }), [3, 7])).toBe(true);
    expect(isPicked(change({ optional: true, inbound_id: 7 }), [3])).toBe(false);
  });

  it("is never ticked for an offer without a protocol", () => {
    expect(isPicked(change({ optional: true }), [])).toBe(false);
    expect(isPicked(change({ optional: true }), [undefined as unknown as number])).toBe(false);
  });

  it("takes protocol 0 for a protocol", () => {
    expect(isPicked(change({ optional: true, inbound_id: 0 }), [0])).toBe(true);
  });
});

describe("the parts of a plan", () => {
  const own = change({ code: "site", inbound_id: 1 });
  const offer = change({ code: "auto_off", optional: true, inbound_id: 2 });
  const bare = change({ code: "udp_ports", optional: true });
  const left = change({ code: "no_site", manual: true, inbound_id: 3 });
  const leftOffer = change({ code: "ssh_open", manual: true, optional: true, inbound_id: 4 });
  const later = change({ code: "router_on", node: 5, optional: false });
  const plan = [offer, own, left, bare, leftOffer, later];

  it("does by itself what is neither left to the admin nor only offered, in the plan's order", () => {
    expect(planParts(plan, []).todo).toEqual([own, later]);
  });

  it("offers what is optional, what is also left to the admin among it", () => {
    expect(planParts(plan, []).offers).toEqual([offer, bare, leftOffer]);
  });

  it("leaves to the admin what is manual, an offer among it too", () => {
    expect(planParts(plan, []).manual).toEqual([left, leftOffer]);
  });

  it("applies what it does by itself, then the ticked offers in the plan's order", () => {
    expect(planParts(plan, []).toApply).toEqual([own, later]);
    expect(planParts(plan, [4, 2]).toApply).toEqual([own, later, offer, leftOffer]);
  });

  it("applies no change that is not an offer for a ticked protocol", () => {
    expect(planParts(plan, [1, 3]).toApply).toEqual([own, later]);
  });

  it("is empty for an empty plan", () => {
    expect(planParts([], [2])).toEqual({ todo: [], offers: [], toApply: [], manual: [] });
  });
});

describe("whether the changes move what clients connect to", () => {
  it("is so for a protocol moved to 443 or off it, and for a new camouflage site", () => {
    for (const code of ["through_443", "direct", "site"] as const) expect(movesClients([change(), change({ code })])).toBe(true);
  });

  it("is not so for the changes clients do not see, nor for none", () => {
    expect(movesClients([change({ code: "port" }), change({ code: "router_on" }), change({ code: "front_page" }), change({ code: "fragment" })])).toBe(false);
    expect(movesClients([])).toBe(false);
  });
});

describe("the changes by node", () => {
  it("keeps the nodes in the order their first change comes, each with its changes in order", () => {
    const a1 = change({ node: 3, node_name: "Frankfurt", code: "site" });
    const b1 = change({ node: 0, code: "panel_page" });
    const a2 = change({ node: 3, node_name: "Frankfurt", code: "port" });
    expect(groupByNode([a1, b1, a2])).toEqual([
      { node: 3, name: "Frankfurt", changes: [a1, a2] },
      { node: 0, name: "", changes: [b1] },
    ]);
  });

  it("names a node by its first change", () => {
    const first = change({ node: 4, node_name: "" });
    const second = change({ node: 4, node_name: "Amsterdam" });
    expect(groupByNode([first, second])).toEqual([{ node: 4, name: "", changes: [first, second] }]);
  });

  it("is empty for no changes", () => {
    expect(groupByNode([])).toEqual([]);
  });
});
