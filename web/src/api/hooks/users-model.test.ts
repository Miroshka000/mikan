import { describe, expect, it } from "vitest";
import type { MorePage, UsersPage } from "../user-cache";
import { nextPageOf } from "./users-model";

type MoreRead = Parameters<typeof nextPageOf>[0];
type MoreAt = Parameters<typeof nextPageOf>[1];

/** The read of the pages after the first: idle and empty unless told otherwise. */
const read = (r: Partial<MoreRead> = {}): MoreRead => ({ hasNextPage: false, isFetchingNextPage: false, isPending: false, isFetching: false, isError: false, error: null, ...r });
/** A first page of a list of `total` that shows `shown` of them; only what the button reads is meaningful. */
const page = (total: number, shown: number) => ({ total, items: Array.from({ length: shown }, (_, i) => ({ id: total - i })) }) as unknown as UsersPage;
/** The pages after the first, come after a first page of nine that showed three. */
const loaded = [{ after: "9:7" }] as unknown as MorePage[];
/** Not asked for under this filter: the first page of nine shows three. */
const idle: MoreAt = { wanted: false, loaded: undefined, first: page(9, 3), stale: "" };
/** Asked for and come. */
const come: MoreAt = { wanted: true, loaded, first: page(9, 3), stale: "" };
const failed = new Error("timeout");

describe("the button for more of the users page", () => {
  it("shows while the first page ends before the list does, until the pages after it are come", () => {
    expect(nextPageOf(read(), idle).hasNextPage).toBe(true);
    expect(nextPageOf(read(), { ...idle, first: page(3, 3) }).hasNextPage).toBe(false);
    // The first read of the pages after it is under way: the first page still decides.
    expect(nextPageOf(read({ hasNextPage: false, isPending: true, isFetching: true }), { ...idle, wanted: true }).hasNextPage).toBe(true);
  });

  it("does not show without a first page of this filter, or with an empty one", () => {
    expect(nextPageOf(read(), { ...idle, first: undefined }).hasNextPage).toBe(false);
    expect(nextPageOf(read(), { ...idle, first: page(9, 0) }).hasNextPage).toBe(false);
  });

  it("follows the pages after the first once they came, and stays while they follow another end", () => {
    expect(nextPageOf(read({ hasNextPage: true }), come).hasNextPage).toBe(true);
    expect(nextPageOf(read({ hasNextPage: false }), come).hasNextPage).toBe(false);
    expect(nextPageOf(read({ hasNextPage: false }), { ...come, stale: "10:16" }).hasNextPage).toBe(true);
    // The pages decide then, even with a first page that would end the list.
    expect(nextPageOf(read({ hasNextPage: true }), { ...come, first: page(3, 3) }).hasNextPage).toBe(true);
  });

  it("waits while the next page, the first read of the pages or a read of them for a new end is under way", () => {
    expect(nextPageOf(read({ isFetchingNextPage: true, isFetching: true }), come).isFetchingNextPage).toBe(true);
    expect(nextPageOf(read({ isPending: true, isFetching: true }), { ...idle, wanted: true }).isFetchingNextPage).toBe(true);
    expect(nextPageOf(read({ isFetching: true }), { ...come, stale: "10:16" }).isFetchingNextPage).toBe(true);
  });

  it("does not wait for a read that is not one of those", () => {
    // The pages read again after a change of users, the same end followed: the button stays as it was.
    expect(nextPageOf(read({ isFetching: true }), come).isFetchingNextPage).toBe(false);
    // Pending with nothing read: the read is not asked for, or paused offline.
    expect(nextPageOf(read({ isPending: true }), { ...idle, wanted: true }).isFetchingNextPage).toBe(false);
    expect(nextPageOf(read({ isFetchingNextPage: true, isPending: true, isFetching: true }), idle).isFetchingNextPage).toBe(false);
  });

  it("tells why the last read failed once it is over, for this filter only", () => {
    expect(nextPageOf(read({ isError: true, error: failed }), come).nextPageError).toBe(failed);
    expect(nextPageOf(read({ isError: true, error: failed, isFetching: true }), come).nextPageError).toBeNull();
    expect(nextPageOf(read({ isError: true, error: failed }), idle).nextPageError).toBeNull();
    expect(nextPageOf(read(), come).nextPageError).toBeNull();
  });

  it("reads of the query only the fields that decide: it re-renders for the fields it saw read", () => {
    const seen = new Set<PropertyKey>();
    const watched = (r: MoreRead) =>
      new Proxy(r, {
        get: (target, key) => {
          seen.add(key);
          return Reflect.get(target, key);
        },
      });
    nextPageOf(watched(read({ isError: true, error: failed })), idle);
    expect([...seen]).toEqual([]);
    nextPageOf(watched(read({ hasNextPage: true })), come);
    expect(seen.has("error")).toBe(false);
  });
});
