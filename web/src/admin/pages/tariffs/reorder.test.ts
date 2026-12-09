import { describe, expect, it } from "vitest";
import { draftOrder, moveId, orderChanged, orderIds, tariffOrder } from "./reorder";

describe("tariffOrder", () => {
  it("puts the tariffs by their place, then by id", () => {
    const tariffs = [
      { id: 4, sort: 2 },
      { id: 9, sort: 1 },
      { id: 2, sort: 3 },
      { id: 7, sort: 1 },
    ];
    expect(tariffOrder(tariffs)).toEqual([7, 9, 4, 2]);
  });

  it("goes by id when no tariff has a place yet", () => {
    expect(tariffOrder([{ id: 3, sort: 0 }, { id: 1, sort: 0 }, { id: 2, sort: 0 }])).toEqual([1, 2, 3]);
  });

  it("leaves the list it was given as it was", () => {
    const tariffs = [
      { id: 2, sort: 2 },
      { id: 1, sort: 1 },
    ];
    expect(tariffOrder(tariffs)).toEqual([1, 2]);
    expect(tariffs).toEqual([
      { id: 2, sort: 2 },
      { id: 1, sort: 1 },
    ]);
  });

  it("is empty for no tariffs", () => {
    expect(tariffOrder([])).toEqual([]);
  });
});

describe("orderIds", () => {
  it("gives a copy of the current order without a draft", () => {
    const current = [3, 1, 2];
    const ids = orderIds(null, current);
    expect(ids).toEqual([3, 1, 2]);
    expect(ids).not.toBe(current);
  });

  it("keeps the draft's order of the tariffs still there", () => {
    expect(orderIds([2, 3, 1], [1, 2, 3])).toEqual([2, 3, 1]);
  });

  it("drops the tariffs that are gone", () => {
    expect(orderIds([2, 5, 3, 1], [1, 2, 3])).toEqual([2, 3, 1]);
  });

  it("puts new tariffs at the end, in the current order", () => {
    expect(orderIds([2, 1], [6, 1, 2, 4])).toEqual([2, 1, 6, 4]);
  });

  it("never repeats a tariff", () => {
    const ids = orderIds([3, 1, 3, 1], [1, 2, 3]);
    expect(ids).toEqual([3, 1, 2]);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("leaves the lists it was given as they were", () => {
    const draft = [2, 9, 1];
    const current = [1, 2, 3];
    orderIds(draft, current);
    expect(draft).toEqual([2, 9, 1]);
    expect(current).toEqual([1, 2, 3]);
  });
});

describe("moveId", () => {
  it("moves a tariff a place up", () => {
    expect(moveId([1, 2, 3], 2, -1)).toEqual([1, 3, 2]);
  });

  it("moves a tariff a place down", () => {
    expect(moveId([1, 2, 3], 0, 1)).toEqual([2, 1, 3]);
  });

  it("keeps the order past either end", () => {
    const ids = [1, 2, 3];
    const top = moveId(ids, 0, -1);
    const bottom = moveId(ids, 2, 1);
    expect(top).toEqual([1, 2, 3]);
    expect(bottom).toEqual([1, 2, 3]);
    expect(top).not.toBe(ids);
    expect(bottom).not.toBe(ids);
  });

  it("leaves the list it was given as it was", () => {
    const ids = [1, 2, 3];
    moveId(ids, 1, 1);
    expect(ids).toEqual([1, 2, 3]);
  });
});

describe("orderChanged", () => {
  it("is false for the same order", () => {
    expect(orderChanged([3, 1, 2], [3, 1, 2])).toBe(false);
    expect(orderChanged([], [])).toBe(false);
  });

  it("is true for another length", () => {
    expect(orderChanged([1, 2], [1, 2, 3])).toBe(true);
    expect(orderChanged([1, 2, 3], [1, 2])).toBe(true);
  });

  it("is true when any place differs", () => {
    expect(orderChanged([2, 1, 3], [1, 2, 3])).toBe(true);
    expect(orderChanged([1, 3, 2], [1, 2, 3])).toBe(true);
  });
});

describe("draftOrder", () => {
  it("keeps an order that differs from the saved one", () => {
    const next = [2, 1, 3];
    expect(draftOrder(next, [1, 2, 3])).toBe(next);
  });

  it("drops an order put back where it was saved", () => {
    expect(draftOrder([1, 2, 3], [1, 2, 3])).toBeNull();
  });
});
