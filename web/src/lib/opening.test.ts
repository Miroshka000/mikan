import { describe, expect, it } from "vitest";
import { openingAfter, openingShut, type Opening } from "./opening";

type Rec = { id: number };
const a: Rec = { id: 1 };
const b: Rec = { id: 2 };
const start: Opening<Rec> = { asked: null, record: null, key: 0 };

describe("a drawer's opening", () => {
  it("is a new key for each record opened, and the same one while the page asks the same", () => {
    const first = openingAfter(start, a);
    expect(first).toEqual({ asked: a, record: a, key: 1 });
    expect(openingAfter(first, a)).toBe(first);
    expect(openingAfter(first, b)).toEqual({ asked: b, record: b, key: 2 });
  });

  it("keeps the record while the drawer slides shut, and lets it go once it is shut", () => {
    const shutting = openingAfter(openingAfter(start, a), null);
    expect(shutting).toEqual({ asked: null, record: a, key: 1 });
    expect(openingShut(shutting)).toEqual({ asked: null, record: null, key: 1 });
  });

  it("is a new key for the same record opened again, while it slides shut or after", () => {
    const shutting = openingAfter(openingAfter(start, a), null);
    expect(openingAfter(shutting, a).key).toBe(2);
    expect(openingAfter(openingShut(shutting), a)).toEqual({ asked: a, record: a, key: 2 });
  });

  it("keeps a record opened again before the last one finished sliding shut", () => {
    const again = openingAfter(openingAfter(openingAfter(start, a), null), b);
    expect(openingShut(again)).toBe(again);
  });

  it("opens a form of nothing as true", () => {
    expect(openingAfter<true>({ asked: null, record: null, key: 0 }, true)).toEqual({ asked: true, record: true, key: 1 });
  });
});
