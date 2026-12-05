// Where a connection, or a node's relay, leaves to the internet, and what keeps its traffic
// from getting there: the exit node is off, gone or does not answer, or WARP on the node is
// not set up. The servers page, the cascade, the protocol's form and the topology warn alike.
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";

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

/** The route in a word or two: «Напрямую», «WARP» or the exit node's name. */
export function exitLabel(route: ExitRoute, nodes: readonly Node[] | undefined): string {
  if (route.outbound === "direct") return t("inbounds.outboundDirect");
  if (route.outbound === "warp") return "WARP";
  const exit = nodes?.find((n) => n.id === route.exit_node_id);
  return exit ? nodeLabel(exit) : `#${route.exit_node_id ?? "?"}`;
}

/** The warning of a problem, naming the exit node where there is one. */
export function exitProblemText(problem: ExitProblem, route: ExitRoute, nodes: readonly Node[] | undefined): string {
  return t(`inbounds.exitProblem.${problem}`, { node: exitLabel(route, nodes) });
}

/** The route of an inbound as it is saved. */
export const inboundRoute = (i: Pick<Schemas["InboundView"], "outbound" | "exit_node_id">): ExitRoute => ({ outbound: i.outbound, exit_node_id: i.exit_node_id });
