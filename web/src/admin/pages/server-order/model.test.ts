import { describe, expect, it } from "vitest";
import type { Inbound, Schemas } from "../../../api/client";
import {
  arrangeBlocks,
  byExit,
  byNodes,
  canOrder,
  clientSections,
  draftOf,
  headingKey,
  inBlocks,
  layoutOf,
  moveSection,
  nodesInBlocks,
  readLayout,
  reconcile,
  rowsOf,
  sameOrder,
  savePlan,
  sectionSizes,
  serverPlaces,
  staleOrder,
  type OrderItem,
  type Section,
} from "./model";

type Node = Schemas["NodeInfo"];

const item = (host_id: number, node_id: number, inbound_id: number, served = true, section_id = 0): OrderItem => ({
  host_id,
  node_id,
  inbound_id,
  default: true,
  address: "",
  port: 0,
  cdn: false,
  name: `s${host_id}`,
  served,
  for_some: false,
  section_id,
});
const inbound = (id: number, node_id: number, extra: Partial<Inbound> = {}) => ({ id, node_id, enabled: true, ...extra }) as Inbound;
const node = (id: number, enabled = true) => ({ id, enabled }) as Node;
const section = (id: number, name = `S${id}`, prefix = ""): Section => ({ id, name, prefix });

// NL (1) and DE (2) serve directly; RU (3) is a bridge whose protocols leave through NL and DE.
const nodes = [node(1), node(2), node(3)];
const inbounds = [inbound(10, 1), inbound(20, 2), inbound(30, 3, { exit_node_id: 1, outbound: "node" }), inbound(31, 3, { exit_node_id: 2, outbound: "node" }), inbound(32, 3)];
const items = [item(100, 3, 30), item(101, 1, 10), item(102, 3, 31), item(103, 2, 20), item(104, 1, 10), item(105, 3, 32)];
const rows = rowsOf(items, inbounds, nodes);
const ids = items.map((i) => i.host_id);

describe("server order", () => {
  it("groups the servers by node, in the nodes' order, each node's as they were", () => {
    expect(byNodes(ids, rows, [1, 2, 3])).toEqual([101, 104, 103, 100, 102, 105]);
    expect(byNodes(ids, rows, [3, 1])).toEqual([100, 102, 105, 101, 104, 103]);
  });

  it("puts a cascade next to its exit's own servers", () => {
    expect(byExit(ids, rows, [1, 2, 3])).toEqual([100, 101, 104, 102, 103, 105]);
    expect(byExit(ids, rows, [2, 1, 3])).toEqual([102, 103, 100, 101, 104, 105]);
  });

  it("tells why clients do not get a server", () => {
    const off = rowsOf(
      [item(1, 1, 10, false), item(2, 2, 20, false), item(3, 1, 11, false), item(4, 1, 11)],
      [inbound(10, 1, { enabled: false }), inbound(20, 2), inbound(11, 1)],
      [node(1), node(2, false)],
    );
    expect([1, 2, 3, 4].map((id) => off.get(id)?.off)).toEqual(["inbound", "node", "other", undefined]);
  });

  it("keeps a server whose protocol the list does not have yet", () => {
    const r = rowsOf([item(1, 9, 99)], [], []);
    expect(r.get(1)?.inbound).toBeUndefined();
    expect(byNodes([1], r, [1])).toEqual([1]);
  });

  it("knows servers that go node by node", () => {
    expect(inBlocks([1, 1, 2, 3, 3])).toBe(true);
    expect(inBlocks([])).toBe(true);
    expect(inBlocks([1, 2, 1])).toBe(false);
    expect(sameOrder([1, 2], [1, 2])).toBe(true);
    expect(sameOrder([1, 2], [2, 1])).toBe(false);
    expect(sameOrder([1], [1, 2])).toBe(false);
  });

  it("knows servers that go node by node in each section, as the order lists them", () => {
    expect(nodesInBlocks([item(1, 1, 10), item(2, 2, 20), item(3, 1, 10, true, 7)])).toBe(true);
    expect(nodesInBlocks([item(1, 1, 10, true, 7), item(2, 2, 20, true, 8), item(3, 1, 10, true, 8)])).toBe(true);
    expect(nodesInBlocks([item(1, 1, 10, true, 7), item(2, 2, 20, true, 7), item(3, 1, 10, true, 7)])).toBe(false);
    expect(nodesInBlocks([item(1, 1, 10), item(2, 2, 20), item(3, 1, 10)])).toBe(false);
    expect(nodesInBlocks([])).toBe(true);
  });
});

// Fast (7) and Spare (8), in that order; 9 is a section deleted since the list was read.
const sections = [section(7, "Fast", "⚡ "), section(8, "Spare")];
const grouped = [item(1, 1, 10, true, 7), item(2, 1, 10), item(3, 2, 20, true, 8), item(4, 2, 20, true, 7), item(5, 1, 10, true, 9), item(6, 2, 20)];
const s7 = headingKey(7);
const s8 = headingKey(8);

describe("sections of the server order", () => {
  it("lists the servers in no section first, then each section's heading and servers in the sections' order", () => {
    expect(layoutOf(grouped, sections)).toEqual([2, 5, 6, s7, 1, 4, s8, 3]);
    // A section with no servers keeps its heading: a server is dragged under it.
    expect(layoutOf([item(1, 1, 10)], sections)).toEqual([1, s7, s8]);
    expect(layoutOf(grouped, [])).toEqual([1, 2, 3, 4, 5, 6]);
  });

  it("reads the servers, the section of each and the sections' order off the list", () => {
    expect(readLayout([2, s8, 3, 1, s7, 4])).toEqual({ hostIds: [2, 3, 1, 4], sectionIds: [0, 8, 8, 7], sections: [8, 7] });
    expect(readLayout([s7, s8])).toEqual({ hostIds: [], sectionIds: [], sections: [7, 8] });
    expect(readLayout(layoutOf(grouped, sections)).sectionIds).toEqual([0, 0, 0, 7, 7, 8]);
  });

  it("keeps a draft in step with the lists as they change", () => {
    const servers = new Set([1, 2, 3, 4]);
    // Server 5 went; section 9 was deleted, its server 6 goes to the end of the ones in none;
    // section 8 is new and comes last.
    expect(reconcile([2, 5, headingKey(9), 6, s7, 1, 4, 3], new Set([...servers, 6]), [section(7), section(8)])).toEqual([2, 6, s7, 1, 4, 3, s8]);
    // Nothing changed: the draft as it was.
    expect(reconcile([s8, 3, 2, s7, 1, 4], servers, sections)).toEqual([s8, 3, 2, s7, 1, 4]);
  });

  it("moves a section with its servers past the next one", () => {
    const list = [2, s7, 1, 4, s8, 3];
    expect(moveSection(list, 8, -1)).toEqual([2, s8, 3, s7, 1, 4]);
    expect(moveSection(list, 7, 1)).toEqual([2, s8, 3, s7, 1, 4]);
    expect(moveSection(list, 7, -1)).toEqual(list);
    expect(moveSection(list, 8, 1)).toEqual(list);
    expect(moveSection(list, 9, 1)).toEqual(list);
  });

  it("arranges the servers of each section apart, the headings where they are", () => {
    const list = [104, 101, s7, 105, 103, 100, s8, 102];
    expect(arrangeBlocks(list, (block) => byNodes(block, rows, [1, 2, 3]))).toEqual([104, 101, s7, 103, 105, 100, s8, 102]);
  });

  it("numbers the servers across the sections and in each, and counts each section's", () => {
    const list = [2, s7, 1, 4, s8];
    const places = serverPlaces(list);
    expect([...places.keys()]).toEqual([2, 1, 4]);
    expect(places.get(2)).toEqual({ place: 1, section: 0, n: 1, total: 1 });
    expect(places.get(4)).toEqual({ place: 3, section: 7, n: 2, total: 2 });
    expect(places.has(3)).toBe(false);
    expect([...sectionSizes(list)]).toEqual([
      [7, 2],
      [8, 0],
    ]);
  });

  it("saves only what moved", () => {
    const saved = [2, s7, 1, 4, s8, 3];
    expect(savePlan(saved, saved)).toEqual({});
    // A server moved within its section: the servers' order alone, their sections as they are.
    expect(savePlan([2, s7, 4, 1, s8, 3], saved)).toEqual({ servers: { host_ids: [2, 4, 1, 3] } });
    // A server put in another section: its section goes with the order.
    expect(savePlan([2, s7, 1, s8, 4, 3], saved)).toEqual({ servers: { host_ids: [2, 1, 4, 3], section_ids: [0, 7, 8, 8] } });
    // Out of a section, above the first heading.
    expect(savePlan([2, 1, s7, 4, s8, 3], saved)).toEqual({ servers: { host_ids: [2, 1, 4, 3], section_ids: [0, 0, 7, 8] } });
    // The sections swapped: their order, and the servers' as the clients now get them.
    expect(savePlan([2, s8, 3, s7, 1, 4], saved)).toEqual({ sections: [8, 7], servers: { host_ids: [2, 3, 1, 4] } });
    // Two sections with no servers swapped: the servers stay.
    expect(savePlan([1, s8, s7], [1, s7, s8])).toEqual({ sections: [8, 7] });
  });

  it("has something to order with two servers, or one and a section to put it in", () => {
    expect(canOrder(2, 0)).toBe(true);
    expect(canOrder(1, 1)).toBe(true);
    expect(canOrder(1, 0)).toBe(false);
    expect(canOrder(0, 3)).toBe(false);
  });

  it("drops a draft that is the saved list again", () => {
    const saved = [2, s7, 1];
    expect(draftOf([2, s7, 1], saved)).toBeNull();
    expect(draftOf([s7, 2, 1], saved)).toEqual([s7, 2, 1]);
  });

  it("knows a refusal of an order made on lists that changed meanwhile", () => {
    expect(staleOrder({ host_ids: "host_order_mismatch" })).toBe(true);
    expect(staleOrder({ ids: "section_order_mismatch" })).toBe(true);
    expect(staleOrder({ section_ids: "section_not_found" })).toBe(true);
    expect(staleOrder({ section_ids: "host_order_mismatch" })).toBe(true);
    expect(staleOrder({ name: "section_name_taken" })).toBe(false);
    expect(staleOrder({})).toBe(false);
  });

  it("gives the blocks a client with every server sees: served ones only, none's first", () => {
    expect(clientSections(grouped, sections)).toEqual([
      { name: "", servers: ["s2", "s5", "s6"] },
      { name: "Fast", servers: ["s1", "s4"] },
      { name: "Spare", servers: ["s3"] },
    ]);
    // No server in a section: no blocks, the page lists the nodes.
    expect(clientSections([item(1, 1, 10), item(2, 1, 10, true, 9)], sections)).toBeUndefined();
    // The servers in none are all off: the sections alone; a section with no served server has no block.
    expect(clientSections([item(1, 1, 10, false), item(2, 1, 10, true, 8), item(3, 1, 10, false, 7)], sections)).toEqual([{ name: "Spare", servers: ["s2"] }]);
  });
});
