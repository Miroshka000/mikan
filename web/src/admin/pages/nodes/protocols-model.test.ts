import { describe, expect, it } from "vitest";
import { activeTag, FOLDED_ROWS, foldRows, groupByNode, needsLook, orderEntry, shownRows, tagView, toggled } from "./protocols-model";

const node = (id: number, tags: string[] = []) => ({ id, tags });
const row = (id: number, node_id: number, tags: string[] = []) => ({ id, node_id, tags });
const rows = (n: number) => Array.from({ length: n }, (_, i) => row(i + 1, 1));

describe("activeTag", () => {
  it("keeps a tag some node or protocol has, in any letter case", () => {
    expect(activeTag("EU", [node(1, ["eu"])])).toBe("EU");
    expect(activeTag("whitelist", [node(1), row(5, 1, ["Whitelist"])])).toBe("whitelist");
  });
  it("filters nothing by a tag nothing has any more", () => {
    expect(activeTag("gone", [node(1, ["eu"]), row(5, 1)])).toBe("");
    expect(activeTag("", [node(1, ["eu"])])).toBe("");
  });
});

describe("groupByNode", () => {
  it("gives each node its protocols in the panel's order", () => {
    const g = groupByNode([row(1, 2), row(2, 1), row(3, 2)]);
    expect(g.get(2)?.map((r) => r.id)).toEqual([1, 3]);
    expect(g.get(1)?.map((r) => r.id)).toEqual([2]);
    expect(g.get(9)).toBeUndefined();
  });
});

describe("tagView", () => {
  const nodes = [node(1, ["eu"]), node(2), node(3)];
  const grouped = groupByNode([row(10, 1), row(11, 1, ["white"]), row(20, 2, ["EU"]), row(21, 2), row(30, 3)]);

  it("shows everything without a tag", () => {
    const v = tagView(nodes, grouped, "");
    expect(v.nodes.map((n) => n.id)).toEqual([1, 2, 3]);
    expect(shownRows(v).map((r) => r.id)).toEqual([10, 11, 20, 21, 30]);
  });
  it("shows a node with the tag whole and of another node only its tagged protocols", () => {
    const v = tagView(nodes, grouped, "eu");
    expect(v.nodes.map((n) => n.id)).toEqual([1, 2]);
    expect(v.rows.get(1)?.map((r) => r.id)).toEqual([10, 11]);
    expect(v.rows.get(2)?.map((r) => r.id)).toEqual([20]);
    expect(shownRows(v).map((r) => r.id)).toEqual([10, 11, 20]);
  });
  it("leaves out a node when neither it nor any of its protocols has the tag", () => {
    expect(tagView(nodes, grouped, "white").nodes.map((n) => n.id)).toEqual([1]);
    expect(tagView(nodes, grouped, "white").rows.get(1)?.map((r) => r.id)).toEqual([11]);
  });
  it("keeps a tagged node with no protocols", () => {
    const v = tagView([node(4, ["new"])], groupByNode<ReturnType<typeof row>>([]), "new");
    expect(v.nodes.map((n) => n.id)).toEqual([4]);
    expect(shownRows(v)).toEqual([]);
  });
});

describe("foldRows", () => {
  const none = () => false;

  it("shows a short list whole, with nothing to fold", () => {
    expect(foldRows(rows(3), false, none)).toEqual({ shown: rows(3), hidden: 0 });
  });
  it("does not fold away a single row: a button for one row is noise", () => {
    expect(foldRows(rows(FOLDED_ROWS + 1), false, none)).toEqual({ shown: rows(FOLDED_ROWS + 1), hidden: 0 });
  });
  it("folds a long list to its first rows and says how many it leaves out", () => {
    const f = foldRows(rows(9), false, none);
    expect(f.shown.map((r) => r.id)).toEqual([1, 2, 3, 4]);
    expect(f.hidden).toBe(5);
  });
  it("shows the whole list unfolded and still knows it can fold", () => {
    const f = foldRows(rows(9), true, none);
    expect(f.shown).toHaveLength(9);
    expect(f.hidden).toBe(5);
  });
  it("keeps in sight the rows that need a look, in their place", () => {
    const f = foldRows(rows(9), false, (r) => r.id === 7);
    expect(f.shown.map((r) => r.id)).toEqual([1, 2, 3, 4, 7]);
    expect(f.hidden).toBe(4);
  });
  it("shows the list whole when the kept rows leave too few to fold", () => {
    expect(foldRows(rows(7), false, (r) => r.id >= 6).hidden).toBe(0);
    expect(foldRows(rows(7), false, (r) => r.id >= 6).shown).toHaveLength(7);
  });
});

describe("needsLook", () => {
  const inbound = (over: object = {}) => ({ enabled: true, status: "ok" as const, auto: { cut_off: false }, ...over });

  it("sees nothing in a working protocol", () => {
    expect(needsLook(inbound(), false)).toBe(false);
  });
  it("sees a listener error, a name clash, a dead masking site, cut off devices and a broken exit", () => {
    expect(needsLook(inbound({ status: "error" }), false)).toBe(true);
    expect(needsLook(inbound({ sni_clash: { fix: "name", with: ["b"] } }), false)).toBe(true);
    expect(needsLook(inbound({ auto: { cut_off: false, target_ok: false } }), false)).toBe(true);
    expect(needsLook(inbound({ auto: { cut_off: true } }), false)).toBe(true);
    expect(needsLook(inbound(), true)).toBe(true);
  });
  it("does not hold a switched off protocol in sight", () => {
    expect(needsLook(inbound({ enabled: false, status: "error" }), true)).toBe(false);
  });
});

describe("orderEntry", () => {
  it("orders the nodes when there are several, the servers of the only one at once", () => {
    expect(orderEntry(3, 0)).toBe("nodes");
    expect(orderEntry(1, 2)).toBe("servers");
  });
  it("offers nothing with nothing to order", () => {
    expect(orderEntry(1, 0)).toBeNull();
    expect(orderEntry(0, 0)).toBeNull();
  });
});

describe("toggled", () => {
  it("ticks and unticks without touching the set it was given", () => {
    const before = new Set([1]);
    expect([...toggled(before, 2)]).toEqual([1, 2]);
    expect([...toggled(before, 1)]).toEqual([]);
    expect([...before]).toEqual([1]);
  });
});
