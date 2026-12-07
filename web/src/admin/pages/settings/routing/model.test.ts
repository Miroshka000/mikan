import { describe, expect, it } from "vitest";
import { freeListName, withListPatch, type List } from "./model";

const list = (name: string, patch: Partial<List> = {}): List => ({ name, url: "https://example.com/l.yaml", behavior: "classical", format: "yaml", target: "vpn", ...patch });

describe("an own list of rules", () => {
  it("added gets the first name no list has, as the panel takes no name twice", () => {
    expect(freeListName([])).toBe("list-1");
    expect(freeListName([list("list-2")])).toBe("list-1");
    expect(freeListName([list("list-1"), list("list-2")])).toBe("list-3");
    expect(freeListName([list("list-1"), list("list-3")])).toBe("list-2");
  });

  it("of rules of any kind (classical) is never MRS, which holds only domains or addresses", () => {
    expect(withListPatch(list("a", { behavior: "domain", format: "mrs" }), { behavior: "classical" })).toMatchObject({ behavior: "classical", format: "yaml" });
    expect(withListPatch(list("a", { behavior: "domain", format: "text" }), { behavior: "classical" })).toMatchObject({ format: "text" });
    expect(withListPatch(list("a", { behavior: "domain" }), { format: "mrs" })).toMatchObject({ format: "mrs" });
  });
});
