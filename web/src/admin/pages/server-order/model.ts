import type { Inbound, Schemas } from "../../../api/client";
import { moved } from "../../../lib/reorder";
import type { ServerSection } from "../../../sub/types";

type Node = Schemas["NodeInfo"];

/** One server of the subscriptions: an address for clients of a protocol. */
export type OrderItem = Schemas["SubOrderItem"];

/** A section of servers (#347): a heading the clients see some of their servers under. */
export type Section = Schemas["SectionView"];

/** The panel's limits of the sections (domain.SectionsMax, SectionPrefixMax; the name as the API's maxLength). */
export const SECTIONS_MAX = 50;
export const SECTION_NAME_MAX = 48;
export const SECTION_PREFIX_MAX = 16;

/** Why clients get no server now: its protocol is off, its node is, or it does not build. */
type Off = "inbound" | "node" | "other";

/** A server of the list with its protocol and node, as the page knows them. */
export type ServerRow = {
  item: OrderItem;
  inbound?: Inbound;
  node?: Node;
  /** The node its traffic leaves through: a cascade's exit, its own otherwise. */
  exit?: Node;
  off?: Off;
};

/** The servers' rows by address (host_id). A protocol or a node the lists have no more stays out. */
export function rowsOf(items: OrderItem[], inbounds: Inbound[], nodes: Node[]): Map<number, ServerRow> {
  const inboundById = new Map(inbounds.map((i) => [i.id, i]));
  const nodeById = new Map(nodes.map((n) => [n.id, n]));
  return new Map(
    items.map((item) => {
      const inbound = inboundById.get(item.inbound_id);
      const node = nodeById.get(item.node_id);
      const exit = inbound?.exit_node_id ? nodeById.get(inbound.exit_node_id) : node;
      return [item.host_id, { item, inbound, node, exit, off: offOf(item, inbound, node) }];
    }),
  );
}

function offOf(item: OrderItem, inbound: Inbound | undefined, node: Node | undefined): Off | undefined {
  if (item.served) return undefined;
  if (inbound && !inbound.enabled) return "inbound";
  if (node && !node.enabled) return "node";
  return "other";
}

/**
 * ids grouped by the node key gives each one, the groups in the nodes' order (a node it does
 * not list after them), each group in the order it had.
 */
function groupBy(ids: number[], key: (id: number) => number | undefined, nodeOrder: number[]): number[] {
  const rank = new Map(nodeOrder.map((id, i) => [id, i]));
  const of = (id: number) => {
    const node = key(id);
    return node === undefined ? nodeOrder.length : (rank.get(node) ?? nodeOrder.length);
  };
  return ids
    .map((id, i) => ({ id, i, r: of(id) }))
    .sort((a, b) => a.r - b.r || a.i - b.i)
    .map((x) => x.id);
}

/** The servers node by node in the nodes' order, a node's as they were. */
export function byNodes(ids: number[], rows: Map<number, ServerRow>, nodeOrder: number[]): number[] {
  return groupBy(ids, (id) => rows.get(id)?.item.node_id, nodeOrder);
}

/**
 * The servers by the node their traffic leaves through, in the nodes' order: a cascade next
 * to its exit's own servers, the rest as they were.
 */
export function byExit(ids: number[], rows: Map<number, ServerRow>, nodeOrder: number[]): number[] {
  return groupBy(ids, (id) => rows.get(id)?.exit?.id ?? rows.get(id)?.item.node_id, nodeOrder);
}

/** Whether every value of keys comes in one run: the servers of each node go as a block. */
export function inBlocks(keys: number[]): boolean {
  const seen = new Set<number>();
  for (let i = 0; i < keys.length; i++) {
    const k = keys[i]!;
    if (i > 0 && keys[i - 1] === k) continue;
    if (seen.has(k)) return false;
    seen.add(k);
  }
  return true;
}

/**
 * Whether the servers of each node come in one run within each section, items as the order
 * lists them (the ones in none, then each section's): a node's servers in two sections are apart
 * by design, and the nodes' order puts them together section by section.
 */
export function nodesInBlocks(items: readonly OrderItem[]): boolean {
  let start = 0;
  for (let i = 1; i <= items.length; i++) {
    if (i < items.length && items[i]!.section_id === items[start]!.section_id) continue;
    if (!inBlocks(items.slice(start, i).map((s) => s.node_id))) return false;
    start = i;
  }
  return true;
}

/** Whether two orders are the same. */
export function sameOrder<T>(a: readonly T[], b: readonly T[]): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

/**
 * A row of the order's list: a server by its address (host_id), or a section's heading, "s" and
 * the section's id. A server is in the section of the heading above it; one above the first
 * heading is in none, as the clients get those first.
 */
export type OrderKey = number | `s${number}`;

/** The key of a section's heading. */
type HeadingKey = Extract<OrderKey, string>;

/** The key of section id's heading. */
export const headingKey = (id: number): HeadingKey => `s${id}`;

/** The section of a heading's key. */
export const sectionOfHeading = (key: HeadingKey): number => Number(key.slice(1));

/** A part of the list: a section's servers (0: the ones in none) in order. */
type Block = { section: number; servers: number[] };

/** The blocks of a list: the servers in none (maybe none of them), then each heading's. */
function blocksOf(layout: readonly OrderKey[]): Block[] {
  const blocks: Block[] = [{ section: 0, servers: [] }];
  for (const key of layout) {
    if (typeof key === "number") blocks[blocks.length - 1]!.servers.push(key);
    else blocks.push({ section: sectionOfHeading(key), servers: [] });
  }
  return blocks;
}

/** The list of blocks: the first one's servers, in none, then each other's heading and servers. */
function layoutFrom([none, ...sections]: readonly Block[]): OrderKey[] {
  return [...(none?.servers ?? []), ...sections.flatMap((b) => [headingKey(b.section), ...b.servers])];
}

/**
 * The list as the panel has it: the servers in no section, then each section's heading and its
 * servers, the sections in their order, the servers of each as items lists them. A server of a
 * section the list does not know is in none, as the profiles take it.
 */
export function layoutOf(items: readonly OrderItem[], sections: readonly Section[]): OrderKey[] {
  const none: Block = { section: 0, servers: [] };
  const blocks = [none, ...sections.map((s): Block => ({ section: s.id, servers: [] }))];
  const byId = new Map(blocks.map((b) => [b.section, b]));
  for (const item of items) (byId.get(item.section_id) ?? none).servers.push(item.host_id);
  return layoutFrom(blocks);
}

/** What a list says: its servers in order with the section of each side by side (0: none), and its sections in order. */
export function readLayout(layout: readonly OrderKey[]): { hostIds: number[]; sectionIds: number[]; sections: number[] } {
  const blocks = blocksOf(layout);
  return {
    hostIds: blocks.flatMap((b) => b.servers),
    sectionIds: blocks.flatMap((b) => b.servers.map(() => b.section)),
    sections: blocks.slice(1).map((b) => b.section),
  };
}

/**
 * The draft as the lists are now. A server no more there leaves it (one added shows once the
 * draft is saved or dropped). The servers of a section deleted meanwhile go to the end of the
 * ones in none, where the panel put them; a section added meanwhile comes last, with no servers.
 */
export function reconcile(draft: readonly OrderKey[], servers: { has: (id: number) => boolean }, sections: readonly Section[]): OrderKey[] {
  const known = new Set(sections.map((s) => s.id));
  const [none, ...rest] = blocksOf(draft).map((b) => ({ ...b, servers: b.servers.filter((id) => servers.has(id)) }));
  const kept = rest.filter((b) => known.has(b.section));
  const freed = rest.filter((b) => !known.has(b.section)).flatMap((b) => b.servers);
  const added = sections.filter((s) => !kept.some((b) => b.section === s.id)).map((s) => ({ section: s.id, servers: [] }));
  return layoutFrom([{ section: 0, servers: [...(none?.servers ?? []), ...freed] }, ...kept, ...added]);
}

/** The list with section id's block, its heading and servers, moved past the next section's block that way; at an end, the list as it is. */
export function moveSection(layout: readonly OrderKey[], id: number, step: -1 | 1): OrderKey[] {
  const [none, ...sections] = blocksOf(layout);
  const i = sections.findIndex((b) => b.section === id);
  if (!none || i < 0 || i + step < 0 || i + step >= sections.length) return [...layout];
  return layoutFrom([none, ...moved(sections, i, step)]);
}

/** The list with arrange put to the servers of each block apart, the ones in none and each section's; the headings stay. */
export function arrangeBlocks(layout: readonly OrderKey[], arrange: (ids: number[]) => number[]): OrderKey[] {
  return layoutFrom(blocksOf(layout).map((b) => ({ ...b, servers: arrange(b.servers) })));
}

/** Where a server stands: its place in the subscription, from 1, and in its section (0: none), n of total. */
export type ServerPlace = { place: number; section: number; n: number; total: number };

/** Where each server of the list stands, by address; a heading takes no place. */
export function serverPlaces(layout: readonly OrderKey[]): Map<number, ServerPlace> {
  const out = new Map<number, ServerPlace>();
  for (const b of blocksOf(layout)) {
    b.servers.forEach((id, i) => out.set(id, { place: out.size + 1, section: b.section, n: i + 1, total: b.servers.length }));
  }
  return out;
}

/** Whether a list of so many servers and sections has something to order: servers to move, or one and sections to put it in. */
export function canOrder(servers: number, sections: number): boolean {
  return servers > 1 || (servers > 0 && sections > 0);
}

/** How many servers each section of the list has, by its id. */
export function sectionSizes(layout: readonly OrderKey[]): Map<number, number> {
  return new Map(blocksOf(layout).slice(1).map((b) => [b.section, b.servers.length]));
}

/** What a save sends: the sections' order (PUT /sections/order), the servers' (PUT /inbounds/order). */
export type OrderSave = { sections?: number[]; servers?: Schemas["OrderServersInputBody"] };

/**
 * What a save of the list sends, the panel having saved: the sections' order when it moved; the
 * servers' when they or their sections did, the servers' sections only then (a list read before
 * another change of them does not put them back). The servers' order follows the list as the
 * clients get it, so the nodes follow their first servers there.
 */
export function savePlan(layout: readonly OrderKey[], saved: readonly OrderKey[]): OrderSave {
  const now = readLayout(layout);
  const was = readLayout(saved);
  const sectionOf = new Map(was.hostIds.map((id, i) => [id, was.sectionIds[i]]));
  const regrouped = now.hostIds.some((id, i) => now.sectionIds[i] !== (sectionOf.get(id) ?? 0));
  const plan: OrderSave = {};
  if (!sameOrder(now.sections, was.sections)) plan.sections = now.sections;
  if (regrouped) plan.servers = { host_ids: now.hostIds, section_ids: now.sectionIds };
  else if (!sameOrder(now.hostIds, was.hostIds)) plan.servers = { host_ids: now.hostIds };
  return plan;
}

/** A draft that is the saved list again is none: the list follows the panel's then. */
export function draftOf(next: OrderKey[], saved: readonly OrderKey[]): OrderKey[] | null {
  return sameOrder(next, saved) ? null : next;
}

/**
 * The panel refused an order made on lists that changed meanwhile: a server or a section came or
 * went. codes are the refusal's codes by field (ApiError.codes).
 */
export function staleOrder(codes: Readonly<Record<string, string>>): boolean {
  const sectionIds = codes["section_ids"];
  return codes["host_ids"] === "host_order_mismatch" || codes["ids"] === "section_order_mismatch" || sectionIds === "section_not_found" || sectionIds === "host_order_mismatch";
}

/**
 * The blocks a client given every server sees on its page (subsrc.infoSections): the servers it
 * gets now, by name, the ones in none first with no heading, then each section with some.
 * undefined when none is in a section: the page lists the nodes then.
 */
export function clientSections(items: readonly OrderItem[], sections: readonly Section[]): ServerSection[] | undefined {
  const served = items.filter((i) => i.served);
  const known = new Set(sections.map((s) => s.id));
  if (!served.some((i) => known.has(i.section_id))) return undefined;
  const names = (id: number) => served.filter((i) => (known.has(i.section_id) ? i.section_id : 0) === id).map((i) => i.name);
  return [{ name: "", servers: names(0) }, ...sections.map((s) => ({ name: s.name, servers: names(s.id) }))].filter((b) => b.servers.length > 0);
}
