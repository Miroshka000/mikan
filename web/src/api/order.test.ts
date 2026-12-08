import { MutationObserver, QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { orderMutationOptions } from "./hooks";

type Row = { id: number };
const key = ["folders"] as const;
const shown = (qc: QueryClient) => qc.getQueryData<Row[]>(key)?.map((r) => r.id);
// The promises of the cache and of the saves settle in microtasks and timeouts of 0.
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

/** A panel that answers each save when told to: answer(i) or refuse(i). */
function panel() {
  const sent: number[][] = [];
  const ends: { resolve: () => void; reject: (e: Error) => void }[] = [];
  const save = (ids: number[]) =>
    new Promise<void>((resolve, reject) => {
      sent.push(ids);
      ends.push({ resolve, reject });
    });
  return { sent, save, answer: (i: number) => ends[i]!.resolve(), refuse: (i: number) => ends[i]!.reject(new Error("refused")) };
}

function setup() {
  const qc = new QueryClient();
  qc.setQueryData<Row[]>(key, [{ id: 1 }, { id: 2 }, { id: 3 }]);
  const read = vi.spyOn(qc, "invalidateQueries");
  const p = panel();
  const onError = vi.fn();
  const order = new MutationObserver(qc, orderMutationOptions(qc, { keys: [key, ["groups"]], save: p.save, ids: (ids: number[]) => ids, onError }));
  // A refused save is told by onError; the promise mutate gives is not the page's to catch.
  const move = (ids: number[]) => void order.mutate(ids).catch(() => {});
  return { qc, read, p, onError, move };
}

describe("a list's order saved at each move", () => {
  it("shows each move at once and sends the next only after the last one is answered", async () => {
    const { qc, p, move } = setup();
    move([2, 1, 3]);
    move([2, 3, 1]);
    await settle();
    expect(shown(qc)).toEqual([2, 3, 1]);
    expect(p.sent).toEqual([[2, 1, 3]]);
    p.answer(0);
    await settle();
    expect(p.sent).toEqual([
      [2, 1, 3],
      [2, 3, 1],
    ]);
  });

  it("reads the lists again once, after the last save, not over a move still on its way", async () => {
    const { qc, read, p, move } = setup();
    move([2, 1, 3]);
    move([2, 3, 1]);
    await settle();
    p.answer(0);
    await settle();
    expect(read).not.toHaveBeenCalled();
    expect(shown(qc)).toEqual([2, 3, 1]);
    p.answer(1);
    await settle();
    expect(read.mock.calls.map(([f]) => f?.queryKey)).toEqual([key, ["groups"]]);
  });

  it("says why a save was refused and reads the panel's order after the last", async () => {
    const { read, p, onError, move } = setup();
    move([2, 1, 3]);
    move([3, 2, 1]);
    await settle();
    p.refuse(0);
    await settle();
    expect(onError).toHaveBeenCalledTimes(1);
    expect(read).not.toHaveBeenCalled();
    p.refuse(1);
    await settle();
    expect(onError).toHaveBeenCalledTimes(2);
    expect(read).toHaveBeenCalledTimes(2);
  });
});
