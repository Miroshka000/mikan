// The servers block of the subscription page and the Mini App: the subscriber's servers by the
// sections of servers they are in (#347), or its nodes when none of its servers is in one.
import type { Info, ServerSection } from "./types";

/** What the servers block lists: the sections' blocks (the ones in none first, with no heading), or the nodes. */
type ServersBlock = { sections: ServerSection[] } | { nodes: string[] };

/** What the servers block lists for info; null: nothing, the block is not shown. A section without servers has no block. */
export function serversBlock(info: Pick<Info, "sections" | "locations">): ServersBlock | null {
  const sections = (info.sections ?? []).filter((s) => s.servers.length > 0);
  if (sections.length > 0) return { sections };
  return info.locations?.length ? { nodes: info.locations } : null;
}
