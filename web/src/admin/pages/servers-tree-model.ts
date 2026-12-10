// The servers a tariff or a client group chose, as the form's tree holds them, and what a click
// in the tree makes of them. Kept pure (no API client), so the rules are tested in node.
import type { Inbound, Schemas, Tariff } from "../../api/client";

/** What a tariff includes as the form holds it: every server, or the chosen nodes (whole,
 * with the protocols added to them later) and protocols. */
export type ServersDraft = { all: boolean; nodes: Set<number>; inbounds: Set<number> };

/** How a node's own checkbox stands. */
export type NodeState = "on" | "off" | "some";

/** What the tree reads of a protocol. */
type Protocol = Pick<Inbound, "id" | "node_id">;

export function serversDraftOf(s: Tariff["servers"] | undefined): ServersDraft {
  return { all: s?.all ?? true, nodes: new Set(s?.nodes ?? []), inbounds: new Set(s?.inbounds ?? []) };
}

export function serversBody(d: ServersDraft): Schemas["ServersBody"] {
  return d.all ? { all: true } : { all: false, nodes: [...d.nodes], inbounds: [...d.inbounds] };
}

/**
 * The nodes the tree shows: those with protocols, then the ones chosen whole that have none now
 * (theirs deleted, or none added yet), with nothing under them. The tree is made of protocols, so
 * such a node would else stay chosen with no box to see or untick it.
 */
export function shownNodes<P>(tree: readonly [number, P[]][], d: ServersDraft): [number, P[]][] {
  const listed = new Set(tree.map(([id]) => id));
  const empty = [...d.nodes].filter((id) => !listed.has(id)).map((id): [number, P[]] => [id, []]);
  return [...tree, ...empty];
}

/** A new draft to change: the form's state is never changed in place. */
const copyOf = (d: ServersDraft): ServersDraft => ({ all: d.all, nodes: new Set(d.nodes), inbounds: new Set(d.inbounds) });

/** Whether protocol i's box is ticked: its node is chosen whole, or the protocol itself. */
export function ticked(d: ServersDraft, i: Protocol): boolean {
  return d.nodes.has(i.node_id) || d.inbounds.has(i.id);
}

/** Node id's own box: on for the node whole, some while only protocols of it are chosen. */
export function nodeBox(d: ServersDraft, id: number, list: readonly Protocol[]): NodeState {
  if (d.nodes.has(id)) return "on";
  return list.some((i) => d.inbounds.has(i.id)) ? "some" : "off";
}

/** Node id, with list its protocols, ticked whole or unticked; either way none of them stays chosen alone. */
export function withNode(d: ServersDraft, id: number, list: readonly Protocol[], on: boolean): ServersDraft {
  const next = copyOf(d);
  for (const i of list) next.inbounds.delete(i.id);
  if (on) next.nodes.add(id);
  else next.nodes.delete(id);
  return next;
}

/** Protocol i, one of list (its node's protocols), ticked or unticked. */
export function withInbound(d: ServersDraft, i: Protocol, list: readonly Protocol[], on: boolean): ServersDraft {
  // Every protocol of the node ticked is the node whole: kept one by one, they would leave out
  // the protocols added to the node later (#402).
  if (on && list.every((x) => x.id === i.id || ticked(d, x))) return withNode(d, i.node_id, list, true);
  const next = copyOf(d);
  if (on) {
    next.inbounds.add(i.id);
    return next;
  }
  // One protocol of a whole node unticked: the others stay, each alone.
  if (next.nodes.delete(i.node_id)) for (const x of list) next.inbounds.add(x.id);
  next.inbounds.delete(i.id);
  return next;
}
