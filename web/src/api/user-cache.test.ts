import { focusManager, InfiniteQueryObserver, QueryClient, type InfiniteData } from "@tanstack/react-query";
import { describe, expect, it } from "vitest";
import { appReportKey } from "./app-reports";
import type { User } from "./client";
import { putUser, qk, usersMoreOptions } from "./hooks";
import { boundaryOf, DEVICE_VIEWS, moreStale, touchedByUser, USER_VIEWS, userIdOf, userOf, withUserRow, type MorePage, type UsersPage } from "./user-cache";

/** A user as the list gives it; only what the tests read is meaningful. */
const user = (id: number, name = `user-${id}`) => ({ id, name, sub_url: `https://vpn.example.com/sub/${id}`, state: "active" }) as unknown as User;
const page = (total: number, ...ids: number[]): UsersPage =>
  ({ items: ids.map((id) => user(id)), total, counts: { active: 0, all: 0, disabled: 0, expired: 0, expiring: 0, limited: 0 }, folder_counts: {}, group_counts: {}, source_counts: {}, users_total: total, hidden_total: 0 }) as UsersPage;
const filter = { state: "all", q: "" } as const;
// The promises of the cache and of the reads settle in microtasks and timeouts of 0.
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

/**
 * The pages after the first one of a list of nine as the users page reads them, three a page
 * (the first page 16, 15, 14): each read takes the rows as the panel has them when it is asked
 * for, and comes when told (answer: every read asked so far, in order; fail: they fail). rename:
 * the change of a client is saved, 12 unless told. retry: how many times a failed read is tried
 * again, at once.
 */
function morePages(qc: QueryClient, retry = 0) {
  const names = new Map<number, string>();
  let asked = 0;
  const reads: { come: () => void; fail: () => void }[] = [];
  const row = (id: number) => user(id, names.get(id));
  const rowsAt = (offset: number) => (offset === 3 ? [row(13), row(12), row(11)] : [row(10), row(9), row(8)]);
  const ask = (offset: number) => {
    const items = rowsAt(offset);
    asked++;
    return new Promise<UsersPage>((resolve, reject) => reads.push({ come: () => resolve({ ...page(9), items }), fail: () => reject(new Error("read failed")) }));
  };
  qc.setQueryData(qk.usersHead(filter, 3), page(9, 16, 15, 14));
  const observer = new InfiniteQueryObserver(qc, { ...usersMoreOptions(filter, 3, 3, ask), retry, retryDelay: 0 });
  const stop = observer.subscribe(() => undefined);
  const rows = () => (qc.getQueryData<InfiniteData<MorePage, number>>(qk.usersMore(filter, 3))?.pages ?? []).flatMap((p) => p.items);
  return {
    observer,
    stop,
    asked: () => asked,
    answer: () => reads.splice(0).forEach((r) => r.come()),
    fail: () => reads.splice(0).forEach((r) => r.fail()),
    rename: (id = 12, to = "renamed") => names.set(id, to),
    ids: () => rows().map((u) => u.id),
    nameOf: (id: number) => rows().find((u) => u.id === id)?.name,
    nameOf12: () => rows().find((u) => u.id === 12)?.name,
  };
}

describe("the user an answer carries", () => {
  it("is the answer itself, a new link's without how the bot sent it, or a next tariff's", () => {
    const u = user(7);
    expect(userOf(u)).toEqual(u);
    expect(userOf({ ...u, telegram_error: "blocked", telegram_notified: false })).toEqual(u);
    expect(userOf({ user: u, switched: true })).toEqual(u);
  });

  it("is none in an answer without one", () => {
    expect(userOf({})).toBeUndefined();
    expect(userOf(undefined)).toBeUndefined();
    expect(userOf({ affected: 3 })).toBeUndefined();
  });

  it("is named by the id of the mutation's arguments", () => {
    expect(userIdOf(7)).toBe(7);
    expect(userIdOf({ id: 7, body: {} })).toBe(7);
    expect(userIdOf({ ids: [1, 2], action: "hide" })).toBeUndefined();
  });
});

describe("a row of the user in the lists kept", () => {
  it("takes the answer in a page and in the pages loaded after the first, and leaves the rest as it was", () => {
    const first = page(1200, 1, 2, 3);
    const more: InfiniteData<UsersPage, number> = { pages: [page(1200, 4, 5), page(1200, 6)], pageParams: [500, 1000] };
    const renamed = user(5, "renamed");
    expect(withUserRow(first, renamed)).toBe(first);
    const next = withUserRow(more, renamed);
    expect(next.pages[0]!.items.map((u) => u.name)).toEqual(["user-4", "renamed"]);
    expect(next.pages[0]!.items[0]).toBe(more.pages[0]!.items[0]);
    expect(next.pages[1]).toBe(more.pages[1]);
    expect(withUserRow(more, user(9))).toBe(more);
  });

  it("goes to the card and to every list of the users page from one answer", async () => {
    const qc = new QueryClient();
    qc.setQueryData(qk.usersHead(filter, 500), page(1200, 1, 2));
    qc.setQueryData(qk.usersMore(filter, 500), { pages: [page(1200, 3, 4)], pageParams: [500] });
    qc.setQueryData([...qk.users, "list", filter, 5], page(2, 4, 8));
    const renamed = user(4, "renamed");
    const before = qc.getQueryData<InfiniteData<UsersPage, number>>(qk.usersMore(filter, 500))!.pages[0]!.items[0];
    await putUser(qc, renamed);
    expect(qc.getQueryData(qk.user(4))).toEqual(renamed);
    const more = qc.getQueryData<InfiniteData<UsersPage, number>>(qk.usersMore(filter, 500))!.pages[0]!;
    expect(more.items[1]).toEqual(renamed);
    expect(more.items[0]).toBe(before);
    expect(qc.getQueryData<UsersPage>([...qk.users, "list", filter, 5])!.items[0]).toEqual(renamed);
    expect(qc.getQueryData<UsersPage>(qk.usersHead(filter, 500))!.items.map((u) => u.name)).toEqual(["user-1", "user-2"]);
  });

  it("is not put back as it was by a read of the card that left before the change", async () => {
    const qc = new QueryClient();
    let answerRead!: (u: User) => void;
    // The card's poll, under way while the change is saved: it answers after the change's answer.
    const read = qc.fetchQuery({ queryKey: qk.user(4), queryFn: () => new Promise<User>((resolve) => (answerRead = resolve)) });
    await putUser(qc, user(4, "renamed"));
    answerRead(user(4, "as it was"));
    await read.catch(() => undefined);
    expect(qc.getQueryData<User>(qk.user(4))?.name).toBe("renamed");
  });

});

/** The change of client 12 saved while `more` reads, then every read asked comes in order. */
async function changeWhileRead(qc: QueryClient, more: ReturnType<typeof morePages>) {
  await settle();
  more.rename();
  await putUser(qc, user(12, "renamed"));
  await settle();
  more.answer();
  await settle();
}

/** The pages after the first loaded, then the next one asked for: it is under way. */
async function nextPageUnderWay(qc: QueryClient, retry = 0) {
  const more = morePages(qc, retry);
  await settle();
  more.answer();
  await settle();
  void more.observer.fetchNextPage();
  await settle();
  return more;
}

// A read of the pages after the first that left before the change and comes after its answer
// would replace every page, the row the answer put there too: it is read again instead, or, a
// read of the next page, it is let come and the row is put again in what it brought (#384).
describe("a row of the user is not put back as it was by a read of the pages after the first under way", () => {
  it("their first read", async () => {
    const qc = new QueryClient();
    const more = morePages(qc);
    await changeWhileRead(qc, more);
    expect(more.nameOf12()).toBe("renamed");
    expect(more.asked()).toBe(2);
    more.stop();
  });

  it("a read of them again", async () => {
    const qc = new QueryClient();
    const more = morePages(qc);
    await settle();
    more.answer();
    await settle();
    void more.observer.refetch();
    await changeWhileRead(qc, more);
    expect(more.nameOf12()).toBe("renamed");
    expect(more.asked()).toBe(3);
    more.stop();
  });

  it("the read of the next page, which goes on and comes with the pages as they were when it was asked for", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    await changeWhileRead(qc, more);
    expect(more.nameOf12()).toBe("renamed");
    // The next page came without the button pressed again, and no page was read twice.
    expect(more.ids()).toEqual([13, 12, 11, 10, 9, 8]);
    expect(more.asked()).toBe(2);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
    more.stop();
  });

  it("the read of the next page under two changes, one of a row of that page", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    more.rename(12);
    await putUser(qc, user(12, "renamed"));
    more.rename(9);
    await putUser(qc, user(9, "renamed"));
    more.answer();
    await settle();
    expect([more.nameOf(12), more.nameOf(9)]).toEqual(["renamed", "renamed"]);
    expect(more.asked()).toBe(2);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
    more.stop();
  });

  it("the read of the next page under two changes of one client, the later one kept", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    more.rename(12, "first");
    await putUser(qc, user(12, "first"));
    more.rename(12, "second");
    await putUser(qc, user(12, "second"));
    more.answer();
    await settle();
    expect(more.nameOf12()).toBe("second");
    expect(more.ids()).toEqual([13, 12, 11, 10, 9, 8]);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
    more.stop();
  });
});

describe("a row of the user changed while the next page is read, the read under way", () => {
  it("the read of the next page asked for again while the change is put, which comes with the row too", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    more.rename();
    const put = putUser(qc, user(12, "renamed"));
    // Asked for once more before the row is written: this read takes the pages as they were.
    void more.observer.fetchNextPage();
    await put;
    await settle();
    more.answer();
    await settle();
    expect(more.nameOf12()).toBe("renamed");
    expect(more.ids()).toEqual([13, 12, 11, 10, 9, 8]);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
    more.stop();
  });

  it("a read of the next page waiting to try again while the tab is hidden, which goes on with the row", async () => {
    const qc = new QueryClient();
    qc.mount();
    focusManager.setFocused(false);
    try {
      const more = await nextPageUnderWay(qc, 1);
      // The first try fails; the tab is hidden, so the second one waits for it.
      more.fail();
      await settle();
      await settle();
      expect(qc.getQueryCache().find({ queryKey: qk.usersMore(filter, 3) })?.state.fetchStatus).toBe("paused");
      more.rename();
      await putUser(qc, user(12, "renamed"));
      focusManager.setFocused(true);
      await settle();
      more.answer();
      await settle();
      expect(more.nameOf12()).toBe("renamed");
      expect(more.ids()).toEqual([13, 12, 11, 10, 9, 8]);
      expect(qc.getQueryCache().hasListeners()).toBe(false);
      more.stop();
    } finally {
      focusManager.setFocused(undefined);
      qc.unmount();
    }
  });

  it("a read of the next page left with the users page, which keeps the row as put", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    more.rename();
    await putUser(qc, user(12, "renamed"));
    // The page is left: its read is called off, and its late answer goes nowhere.
    more.stop();
    await settle();
    more.answer();
    await settle();
    expect(more.nameOf12()).toBe("renamed");
    expect(more.ids()).toEqual([13, 12, 11]);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
  });

  it("a read of the next page that another read replaces, which brings the rows as they are now", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    more.rename();
    await putUser(qc, user(12, "renamed"));
    // Renamed once more elsewhere, then the loaded pages are read again (the first page ends
    // elsewhere): that read calls the next page off and brings the name as it is now.
    more.rename(12, "renamed again");
    void more.observer.refetch();
    await settle();
    more.answer();
    await settle();
    expect(more.nameOf12()).toBe("renamed again");
    expect(more.ids()).toEqual([13, 12, 11]);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
    more.stop();
  });

  it("a read of the next page that fails, which leaves the row as put and the button", async () => {
    const qc = new QueryClient();
    const more = await nextPageUnderWay(qc);
    more.rename();
    await putUser(qc, user(12, "renamed"));
    more.fail();
    await settle();
    expect(more.nameOf12()).toBe("renamed");
    expect(more.ids()).toEqual([13, 12, 11]);
    expect(more.observer.getCurrentResult().hasNextPage).toBe(true);
    expect(qc.getQueryCache().hasListeners()).toBe(false);
    more.stop();
  });
});

describe("the pages after the first page of the users page", () => {
  // The first page of a list newest first as the tests have it: three rows, the next ones after it.
  const head = page(601, 9, 8, 7);
  const after = [{ ...page(601, 6, 5, 4), after: boundaryOf(head) }];

  it("follow a first page that ends where it did, its rows changed or not", () => {
    expect(moreStale(head, after)).toBe(false);
    expect(moreStale(page(601, 9, 8, 7), after)).toBe(false);
    // One added at the top and one gone above the end: the next row is still the one after it.
    expect(moreStale(page(601, 10, 9, 7), after)).toBe(false);
  });

  it("are read again once the first page ends elsewhere: a row is skipped, shown twice or gone", () => {
    // A client added at the top pushes 7 out of the first page and into no page.
    expect(moreStale(page(602, 10, 9, 8), after)).toBe(true);
    // One gone from the first page brings 6 into it: it would show twice.
    expect(moreStale(page(600, 9, 7, 6), after)).toBe(true);
    // One added at the top and one gone after the first page: the same total, another end.
    expect(moreStale(page(601, 10, 9, 8), after)).toBe(true);
    // A page loaded after the end moved, with the pages before it read at the old end.
    const moved = page(602, 10, 9, 8);
    expect(moreStale(moved, [...after, { ...page(602, 3, 2), after: boundaryOf(moved) }])).toBe(true);
  });

  it("keep where the first page ended when they were asked for: a poll of it that comes meanwhile reads them again", async () => {
    const qc = new QueryClient();
    const first = qk.usersHead(filter, 3);
    qc.setQueryData(first, page(6, 16, 15, 14));
    const ask = async () => {
      // Client 17 is added after the panel read this page, and a poll of the first page sent
      // after this page came back before it: 14 is pushed out of the first page, into no page.
      qc.setQueryData(first, page(7, 17, 16, 15));
      return page(6, 13, 12, 11);
    };
    const more = await qc.fetchInfiniteQuery(usersMoreOptions(filter, 3, 3, ask));
    expect(more.pages[0]!.after).toBe(boundaryOf(page(6, 16, 15, 14)));
    expect(moreStale(qc.getQueryData(first), more.pages)).toBe(true);
  });

  it("are nothing to read again before there are any, or before the first page came", () => {
    expect(moreStale(head, [])).toBe(false);
    expect(moreStale(head, undefined)).toBe(false);
    expect(moreStale(undefined, after)).toBe(false);
  });
});

describe("what a change of one user reads again", () => {
  const touched = (key: readonly unknown[], views = USER_VIEWS, cardTold = false) => touchedByUser(key, 7, views, cardTold);

  it("is the first page of every list, not the pages loaded after it unless sorted by a mutable field", () => {
    expect(touched(qk.usersHead(filter, 500))).toBe(true);
    expect(touched([...qk.users, "list", filter, 5])).toBe(true);
    expect(touched(qk.usersMore(filter, 500))).toBe(false);
    expect(touched(qk.usersMore({ ...filter, sort: "created" }, 500))).toBe(false);
    expect(touched(qk.usersMore({ ...filter, sort: "name" }, 500))).toBe(true);
    expect(touched(qk.usersMore({ ...filter, sort: "traffic" }, 500))).toBe(true);
    expect(touched(qk.usersMore({ ...filter, sort: "expiry" }, 500))).toBe(true);
  });

  it("is the user's own views, the card left out when the answer gave it", () => {
    expect(touched(qk.user(7))).toBe(true);
    expect(touched(qk.userTraffic(7))).toBe(true);
    expect(touched(qk.user(7), USER_VIEWS, true)).toBe(false);
    expect(touched(qk.userTraffic(7), USER_VIEWS, true)).toBe(true);
  });

  it("is none of another user's views, nor of the views a change of devices does not move", () => {
    expect(touched(qk.user(8))).toBe(false);
    expect(touched(qk.userTraffic(7), DEVICE_VIEWS)).toBe(false);
    expect(touched(qk.boundDevices(7), DEVICE_VIEWS)).toBe(true);
    expect(touched(qk.inactive(7))).toBe(false);
  });

  it("is the user's app reports, which name the device a report came from", () => {
    expect(touched(appReportKey.user(7), DEVICE_VIEWS)).toBe(true);
    expect(touched(appReportKey.user(7))).toBe(true);
    expect(touched(appReportKey.user(8), DEVICE_VIEWS)).toBe(false);
  });
});
