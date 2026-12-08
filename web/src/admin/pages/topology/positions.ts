// Where the admin put the nodes of the topology, kept in this browser by the node's id on the
// canvas: the next visit opens the same picture, and a node never placed takes the auto layout.
import type { XY } from "./model";

const STORAGE = "mikan.topology.positions";

export type Placed = Readonly<Record<string, XY>>;

const isXY = (v: unknown): v is XY => typeof v === "object" && v !== null && Number.isFinite((v as XY).x) && Number.isFinite((v as XY).y);

export function loadPlaced(): Placed {
  let raw: unknown;
  try {
    raw = JSON.parse(localStorage.getItem(STORAGE) ?? "{}");
  } catch {
    // Storage blocked, or a value this version cannot read: the auto layout it is.
    return {};
  }
  if (typeof raw !== "object" || raw === null) return {};
  return Object.fromEntries(Object.entries(raw).filter((e): e is [string, XY] => isXY(e[1])));
}

/** The kinds of a node's cards, by their id "kind:node" (model.ts serverNodeId, exitNodeId). */
const NODE_KINDS = new Set(["server", "internet", "warp"]);

/**
 * The places of what is still on the map: a node, a profile, a group or a proxy deleted since
 * leaves no place behind in the browser. The routing's places stay while it is not read; the
 * ways out, and a kind of card this version does not know, always stay.
 */
export function livePlaced(p: Placed, nodes: readonly { id: number }[], layer: { profiles: readonly { id: number }[]; group: ReadonlyMap<number, unknown>; outbound: ReadonlyMap<number, unknown> } | null): Placed {
  const nodeIds = new Set(nodes.map((n) => n.id));
  const profiles = new Set(layer?.profiles.map((x) => x.id));
  const live = (id: string): boolean => {
    const cut = id.indexOf(":");
    const kind = id.slice(0, cut);
    const n = Number(id.slice(cut + 1));
    if (NODE_KINDS.has(kind)) return nodeIds.has(n);
    if (!layer) return true;
    if (kind === "profile") return profiles.has(n);
    if (kind === "group") return layer.group.has(n);
    if (kind === "ext") return layer.outbound.has(n);
    return true;
  };
  const kept = Object.entries(p).filter(([id]) => live(id));
  return kept.length === Object.keys(p).length ? p : Object.fromEntries(kept);
}

export function savePlaced(p: Placed) {
  try {
    localStorage.setItem(STORAGE, JSON.stringify(p));
  } catch {
    // Storage blocked or full: the picture holds until the page is closed.
  }
}
