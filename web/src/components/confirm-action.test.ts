import { MutationObserver, QueryClient } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";
import { confirmActionOptions } from "./confirm-action";

type Item = { id: number; name: string };
const folderA: Item = { id: 1, name: "A" };
const folderB: Item = { id: 2, name: "B" };
const lists = [["folders"], ["users"]];
// The promises of the action settle in microtasks and timeouts of 0.
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

/** A delete of folders asked about one at a time, the panel answering each when told to. */
function setup() {
  const qc = new QueryClient();
  const read = vi.spyOn(qc, "invalidateQueries");
  const toast = { ok: vi.fn(), error: vi.fn() };
  let asked: Item | null = null;
  const ends = new Map<number, { resolve: () => void; reject: (e: Error) => void }>();
  const remove = (item: Item) => new Promise<void>((resolve, reject) => void ends.set(item.id, { resolve, reject }));
  const options = confirmActionOptions<Item, void>(qc, toast, (update) => (asked = update(asked)), { mutationFn: remove, invalidate: lists, okText: (f) => `deleted ${f.name}` });
  const action = new MutationObserver(qc, options);
  return {
    read,
    toast,
    ends,
    ask: (item: Item) => (asked = item),
    asked: () => asked,
    // A refusal is said by the toast; the promise mutate gives is not the page's to catch.
    confirm: (item: Item) => void action.mutate(item).catch(() => undefined),
  };
}

describe("the question before an action on one item", () => {
  it("says the action done, shuts its question and reads the lists it changed", async () => {
    const s = setup();
    s.ask(folderA);
    s.confirm(folderA);
    await settle();
    s.ends.get(1)!.resolve();
    await settle();
    expect(s.toast.ok).toHaveBeenCalledWith("deleted A");
    expect(s.asked()).toBeNull();
    expect(s.read.mock.calls.map(([f]) => f?.queryKey)).toEqual(lists);
  });

  it("reads the lists again after a refusal too, with the question left open to try again", async () => {
    const s = setup();
    s.ask(folderA);
    s.confirm(folderA);
    await settle();
    // The folder was deleted in another tab: the list still shows it until it is read again.
    s.ends.get(1)!.reject(new Error("not_found"));
    await settle();
    expect(s.toast.error).toHaveBeenCalledTimes(1);
    expect(s.asked()).toBe(folderA);
    expect(s.read.mock.calls.map(([f]) => f?.queryKey)).toEqual(lists);
  });

  it("shuts only the question it answered: a late answer about one leaves the one asked since", async () => {
    const s = setup();
    s.ask(folderA);
    s.confirm(folderA);
    await settle();
    s.ask(folderB);
    s.ends.get(1)!.resolve();
    await settle();
    expect(s.asked()).toBe(folderB);
  });
});
