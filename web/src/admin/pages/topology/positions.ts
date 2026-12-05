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

export function savePlaced(p: Placed) {
  try {
    localStorage.setItem(STORAGE, JSON.stringify(p));
  } catch {
    // Storage blocked or full: the picture holds until the page is closed.
  }
}
