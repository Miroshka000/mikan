// Where a connection, or a node's relay, leaves to the internet, and what keeps its traffic
// from getting there: the exit node is off, gone or does not answer, or WARP on the node is
// not set up. The servers page, the cascade, the protocol's form and the topology warn alike,
// and tell alike which nodes' cascades a change of the way out moves. No runtime imports here:
// the pure models use it in node tests; the words for these are in exit-text.ts.
import type { Schemas } from "../../../api/client";

type Node = Schemas["NodeInfo"];

export type Outbound = Schemas["InboundView"]["outbound"];

/** A way out: from this server, through its WARP, or through another node. */
export type ExitRoute = { outbound: Outbound; exit_node_id?: number };

/** What WARP on the route's own node says of itself. */
export type WarpState = Pick<Schemas["WarpView"], "configured" | "enabled">;

/**
 * What goes wrong with traffic sent this way. Through a node that is gone, off or silent it
 * does not get out at all; with WARP not set up or off it leaves from this server instead.
 */
export type ExitProblem = "node_missing" | "node_disabled" | "node_offline" | "warp_unset" | "warp_off";

/**
 * The problem of a route, or null while nothing is known to be wrong. `nodes` undefined: the
 * list has not loaded yet; `warp` undefined: the WARP of the route's own node is not known.
 */
export function exitProblem(route: ExitRoute, nodes: readonly Node[] | undefined, warp?: WarpState): ExitProblem | null {
  if (route.outbound === "node") {
    if (!nodes) return null;
    const exit = nodes.find((n) => n.id === route.exit_node_id);
    if (!exit) return "node_missing";
    if (!exit.enabled) return "node_disabled";
    return exit.status === "error" ? "node_offline" : null;
  }
  if (route.outbound === "warp" && warp) {
    if (!warp.configured) return "warp_unset";
    if (!warp.enabled) return "warp_off";
  }
  return null;
}

/** Traffic sent this way stops; the WARP ones only leave from the server itself. */
export const exitStops = (p: ExitProblem | null): boolean => p === "node_missing" || p === "node_disabled" || p === "node_offline";

/** How loud a problem is shown: traffic that stops is an error, WARP that is not on a warning. */
export const exitTone = (p: ExitProblem | null): "bad" | "warn" | null => (p === null ? null : exitStops(p) ? "bad" : "warn");

/** Two routes lead the same way out. */
export const sameRoute = (a: ExitRoute, b: ExitRoute): boolean => a.outbound === b.outbound && (a.outbound !== "node" || a.exit_node_id === b.exit_node_id);

/** The route as the API's bodies carry it: the exit node only with a way out through one. */
export const routeFields = (r: ExitRoute): ExitRoute => (r.outbound === "node" ? { outbound: "node", exit_node_id: r.exit_node_id } : { outbound: r.outbound });

/** A change of the way out of traffic that starts on node `node_id`; `before` is absent for something new. */
export type ExitChange = { node_id: number; before?: ExitRoute; after: ExitRoute };

/**
 * The nodes whose cascade a change of exits moves, each once: the node the traffic starts on
 * and the exit nodes it leaves and takes. Their views (exits, probes, relay sources) are stale.
 */
export function exitChangeNodes(changes: readonly ExitChange[]): number[] {
  const ids = new Set<number>();
  for (const c of changes) {
    ids.add(c.node_id);
    for (const r of [c.before, c.after]) if (r?.outbound === "node" && r.exit_node_id) ids.add(r.exit_node_id);
  }
  return [...ids];
}

/** The route of an inbound as it is saved. */
export const inboundRoute = (i: Pick<Schemas["InboundView"], "outbound" | "exit_node_id">): ExitRoute => ({ outbound: i.outbound, exit_node_id: i.exit_node_id });
