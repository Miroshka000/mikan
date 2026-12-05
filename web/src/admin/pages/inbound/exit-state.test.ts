import { describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { exitChangeNodes, exitProblem, exitStops, exitTone, routeFields, sameRoute } from "./exit-state";
import { exitLabel, exitProblemText } from "./exit-text";

// node-label reaches the API client, which reads the page's address when it loads.
vi.mock("../../../lib/node-label", () => ({ nodeLabel: (n: { name: string }) => n.name }));

type Node = Schemas["NodeInfo"];
const node = (id: number, name: string, over: Partial<Node> = {}) => ({ id, name, local: false, enabled: true, status: "ok", ...over }) as Node;
const nodes = [node(1, "RU"), node(2, "NL"), node(3, "DE", { status: "error" }), node(4, "FI", { enabled: false })];

describe("exitProblem", () => {
  it("sees nothing wrong with a working exit node or a direct way out", () => {
    expect(exitProblem({ outbound: "node", exit_node_id: 2 }, nodes)).toBeNull();
    expect(exitProblem({ outbound: "direct" }, nodes)).toBeNull();
  });
  it("names the exit node that is silent, off or gone", () => {
    expect(exitProblem({ outbound: "node", exit_node_id: 3 }, nodes)).toBe("node_offline");
    expect(exitProblem({ outbound: "node", exit_node_id: 4 }, nodes)).toBe("node_disabled");
    expect(exitProblem({ outbound: "node", exit_node_id: 9 }, nodes)).toBe("node_missing");
  });
  it("says nothing until the nodes or WARP are known", () => {
    expect(exitProblem({ outbound: "node", exit_node_id: 3 }, undefined)).toBeNull();
    expect(exitProblem({ outbound: "warp" }, nodes)).toBeNull();
  });
  it("tells WARP that is not set up from WARP that is off", () => {
    expect(exitProblem({ outbound: "warp" }, nodes, { configured: false, enabled: false })).toBe("warp_unset");
    expect(exitProblem({ outbound: "warp" }, nodes, { configured: true, enabled: false })).toBe("warp_off");
    expect(exitProblem({ outbound: "warp" }, nodes, { configured: true, enabled: true })).toBeNull();
  });
  it("stops traffic only through a broken exit node", () => {
    expect(exitStops("node_offline")).toBe(true);
    expect(exitStops("warp_off")).toBe(false);
    expect(exitStops(null)).toBe(false);
  });
});

describe("exitLabel", () => {
  it("names the way out", () => {
    expect(exitLabel({ outbound: "direct" }, nodes)).toBe(t("inbounds.outboundDirect"));
    expect(exitLabel({ outbound: "warp" }, nodes)).toBe("WARP");
    expect(exitLabel({ outbound: "node", exit_node_id: 2 }, nodes)).toBe("NL");
    expect(exitLabel({ outbound: "node", exit_node_id: 9 }, nodes)).toBe("#9");
  });
  it("puts the exit node's name in the warning", () => {
    expect(exitProblemText("node_offline", { outbound: "node", exit_node_id: 3 }, nodes)).toContain("DE");
  });
});

describe("exitTone", () => {
  it("is an error where traffic stops and a warning for WARP", () => {
    expect(exitTone("node_disabled")).toBe("bad");
    expect(exitTone("warp_unset")).toBe("warn");
    expect(exitTone(null)).toBeNull();
  });
});

describe("sameRoute", () => {
  it("tells exit nodes apart and ignores a stale exit of another way out", () => {
    expect(sameRoute({ outbound: "node", exit_node_id: 2 }, { outbound: "node", exit_node_id: 2 })).toBe(true);
    expect(sameRoute({ outbound: "node", exit_node_id: 2 }, { outbound: "node", exit_node_id: 3 })).toBe(false);
    expect(sameRoute({ outbound: "warp", exit_node_id: 2 }, { outbound: "warp" })).toBe(true);
    expect(sameRoute({ outbound: "direct" }, { outbound: "warp" })).toBe(false);
  });
});

describe("routeFields", () => {
  it("sends the exit node only with a way out through one", () => {
    expect(routeFields({ outbound: "node", exit_node_id: 2 })).toEqual({ outbound: "node", exit_node_id: 2 });
    expect(routeFields({ outbound: "warp", exit_node_id: 2 })).toEqual({ outbound: "warp" });
  });
});

describe("exitChangeNodes", () => {
  it("names the start and the old and new exit nodes once", () => {
    const changes = [
      { node_id: 1, before: { outbound: "node" as const, exit_node_id: 2 }, after: { outbound: "node" as const, exit_node_id: 3 } },
      { node_id: 1, before: { outbound: "direct" as const }, after: { outbound: "node" as const, exit_node_id: 3 } },
    ];
    expect(exitChangeNodes(changes).sort()).toEqual([1, 2, 3]);
  });
  it("leaves out WARP, a direct way and a node not picked yet", () => {
    expect(exitChangeNodes([{ node_id: 5, after: { outbound: "warp" } }])).toEqual([5]);
    expect(exitChangeNodes([{ node_id: 5, before: { outbound: "direct" }, after: { outbound: "node", exit_node_id: 0 } }])).toEqual([5]);
  });
});
