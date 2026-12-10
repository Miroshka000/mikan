import { describe, expect, it } from "vitest";
import { moved, withOrder } from "./reorder";

// A platform as full as it gets: Android's built-in apps and twenty of the admin's (subpage.MaxOwnApps).
const full = ["mikan", "clashfest", "happ", "incy", "v2raytun", "hiddify", "smproxy", ...Array.from({ length: 20 }, (_, i) => `own-${i}`)];

describe("moved", () => {
  it("moves one row of a full list and keeps every other in place", () => {
    const order = moved(full, full.length - 1, -1);
    expect(order).toHaveLength(full.length);
    expect(order.slice(-3)).toEqual(["own-17", "own-19", "own-18"]);
    expect(order.slice(0, -3)).toEqual(full.slice(0, -3));
    expect(moved(full, 0, 1).slice(0, 3)).toEqual(["clashfest", "mikan", "happ"]);
  });

  it("leaves the list it was given as it was", () => {
    const list = ["a", "b"];
    expect(moved(list, 1, -1)).toEqual(["b", "a"]);
    expect(list).toEqual(["a", "b"]);
  });
});

describe("withOrder", () => {
  // The custom fields as the panel lists them: the users' first, then the nodes'.
  const fields = [
    { id: 1, scope: "user" },
    { id: 2, scope: "user" },
    { id: 3, scope: "node" },
    { id: 4, scope: "user" },
    { id: 5, scope: "node" },
  ];
  const ids = (list: readonly { id: number }[]) => list.map((x) => x.id);

  it("puts the whole list in the order given", () => {
    expect(ids(withOrder(fields, [5, 4, 3, 2, 1]))).toEqual([5, 4, 3, 2, 1]);
  });

  it("orders one kind in its own places and leaves the others where they are", () => {
    expect(ids(withOrder(fields, [4, 1, 2]))).toEqual([4, 1, 3, 2, 5]);
    expect(ids(withOrder(fields, [5, 3]))).toEqual([1, 2, 5, 4, 3]);
  });

  it("leaves out an id of no item and a repeated one", () => {
    expect(ids(withOrder(fields, [2, 9, 1, 2]))).toEqual([2, 1, 3, 4, 5]);
  });

  it("keeps the items themselves and leaves the list it was given as it was", () => {
    const out = withOrder(fields, [3, 1]);
    expect(out[0]).toBe(fields[2]);
    expect(ids(fields)).toEqual([1, 2, 3, 4, 5]);
  });

  it("is the list as it was for no ids", () => {
    expect(ids(withOrder(fields, []))).toEqual([1, 2, 3, 4, 5]);
  });
});
