import { describe, expect, it, vi } from "vitest";
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { exitLabel, exitProblem, exitProblemText, exitStops } from "./exit-state";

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
