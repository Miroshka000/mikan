// The words for a way out and for what is wrong with it. Kept apart from exit-state.ts, which
// stays free of runtime imports so the pure models (the topology's included) can use it in tests:
// node-label reaches the API client, which reads the page's address when it loads.
import type { Schemas } from "../../../api/client";
import { t } from "../../../i18n";
import { nodeLabel } from "../../../lib/node-label";
import type { ExitProblem, ExitRoute } from "./exit-state";

type Node = Schemas["NodeInfo"];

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
