// What the dashboard's server card says of the panel's own node: its line under the title and
// the share of its memory in use.
import type { Schemas } from "../../api/client";
import { t } from "../../i18n";
import { uptime } from "../../lib/format";

type NodeView = Schemas["NodeView"];

/** The line under the server card's title: the core and how long it runs while the node answers, else what the card shows. */
export function serverSub(n: NodeView | undefined): string {
  if (!n?.ok) return t("dashboard.nodeState");
  return `${n.core}${n.started_at ? ` · ${t("dashboard.uptime", { uptime: uptime(n.started_at) })}` : ""}`;
}

/** The share of the server's memory in use, in percent; 0 while the node or its memory is unknown. */
export function memPercent(n: NodeView | undefined): number {
  return n && n.system.mem_total ? (n.system.mem_used / n.system.mem_total) * 100 : 0;
}
