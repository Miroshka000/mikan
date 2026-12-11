// A security preset's plan as its drawer reads it: what the preset does by itself, node by
// node, what it only offers, and what it leaves to the admin.
import type { Schemas } from "../../../api/client";

type Change = Schemas["PostureChange"];

/** Whether the box of an offer is ticked: the ticked offers are kept by their protocol. */
export const isPicked = (c: Change, picked: number[]) => c.inbound_id !== undefined && picked.includes(c.inbound_id);

/** The plan's changes by what becomes of them, and what a press on «Apply» sends. */
export function planParts(changes: Change[], picked: number[]): { todo: Change[]; offers: Change[]; toApply: Change[]; manual: Change[] } {
  // What the preset does by itself, and what it only offers: an offer is applied when its box is ticked.
  const todo = changes.filter((c) => !c.manual && !c.optional);
  const offers = changes.filter((c) => c.optional);
  return { todo, offers, toApply: [...todo, ...offers.filter((c) => isPicked(c, picked))], manual: changes.filter((c) => c.manual) };
}

/** Whether the changes move what clients connect to (a port, a camouflage site): they keep the old one until they refresh the subscription. */
export const movesClients = (todo: Change[]) => todo.some((c) => c.code === "through_443" || c.code === "direct" || c.code === "site");

export function groupByNode(changes: Change[]): { node: number; name: string; changes: Change[] }[] {
  const out: { node: number; name: string; changes: Change[] }[] = [];
  for (const c of changes) {
    let g = out.find((x) => x.node === c.node);
    if (!g) out.push((g = { node: c.node, name: c.node_name ?? "", changes: [] }));
    g.changes.push(c);
  }
  return out;
}
