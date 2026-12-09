// A node's state in a word, wherever nodes are listed: the Servers page, the topology, the
// server routing and the dashboard of a panel installed alone.
import { useLocalNode } from "../../../api/hooks";
import type { Schemas } from "../../../api/client";
import { Pill } from "../../../components/ui";
import { t } from "../../../i18n";
import { idleOwn } from "../../../lib/local-node";

/** Whether a node is on and answers the panel; an own node a panel installed alone does not run, as that. */
export function NodeStatus({ n }: { n: Pick<Schemas["NodeInfo"], "local" | "enabled" | "status"> }) {
  const localNode = useLocalNode();
  if (idleOwn(n, localNode)) return <Pill tone="off">{t("nodes.localIdlePill")}</Pill>;
  if (!n.enabled) return <Pill tone="off">{t("nodes.disabled")}</Pill>;
  if (n.status === "ok") return <Pill tone="ok">{t("nodes.online")}</Pill>;
  if (n.status === "error") return <Pill tone="bad">{t("nodes.offline")}</Pill>;
  return <Pill tone="off">{t("nodes.checking")}</Pill>;
}
