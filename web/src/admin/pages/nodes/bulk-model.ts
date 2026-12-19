// Pure helpers for selecting nodes on the Servers page and computing available bulk actions.
import type { Schemas } from "../../../api/client";

type Node = Schemas["NodeInfo"];

export function toggleNodeSelection(selected: ReadonlySet<number>, id: number): Set<number> {
  const next = new Set(selected);
  if (!next.delete(id)) next.add(id);
  return next;
}

export function nodeBulkSummary(chosen: readonly Pick<Node, "id" | "local" | "enabled">[]) {
  const hasEnabled = chosen.some((n) => n.enabled);
  const hasDisabled = chosen.some((n) => !n.enabled);
  const remoteCount = chosen.filter((n) => !n.local).length;
  const hasLocal = chosen.some((n) => n.local);
  return {
    count: chosen.length,
    hasEnabled,
    hasDisabled,
    remoteCount,
    hasLocal,
    canRestart: remoteCount > 0,
  };
}
