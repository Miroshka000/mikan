import { describe, expect, it } from "vitest";
import { livePlaced } from "./positions";

const at = { x: 10, y: 20 };
const placed = { "server:1": at, "server:2": at, "internet:2": at, "warp:1": at, "profile:3": at, "group:4": at, "ext:5": at, "way:direct": at, "new-kind:1": at };
const layer = { profiles: [{ id: 3 }], group: new Map([[4, {}]]), outbound: new Map<number, unknown>() };

describe("the places kept of the map's cards", () => {
  it("leave out those of what was deleted since", () => {
    expect(Object.keys(livePlaced(placed, [{ id: 1 }], layer))).toEqual(["server:1", "warp:1", "profile:3", "group:4", "way:direct", "new-kind:1"]);
  });

  it("keep the routing's while it is not read, and are the same object when nothing goes", () => {
    expect(Object.keys(livePlaced(placed, [{ id: 1 }], null))).toEqual(["server:1", "warp:1", "profile:3", "group:4", "ext:5", "way:direct", "new-kind:1"]);
    const all = { "server:1": at, "way:warp": at };
    expect(livePlaced(all, [{ id: 1 }], layer)).toBe(all);
  });
});
